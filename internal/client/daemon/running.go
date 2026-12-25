package daemon

import (
	"context"
	"errors"
	"fmt"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"

	clientDomain "github.com/nipalab/nipa/internal/client/domain"
	"github.com/nipalab/nipa/internal/client/grpc/daemonpb"
)

// runningPingTimeout is how long a recorded daemon may take to answer before
// it counts as gone. A dead one refuses the connection at once, so only a
// daemon too busy to answer uses it up. A variable for tests.
var runningPingTimeout = 5 * time.Second

// refuseRunning refuses to start while the daemon of the endpoint record
// answers. A live process id is not enough: the record of a daemon that was
// killed stays behind, and the system gives its id to another program.
//
// Waiting for an answer takes time, in which another daemon may publish its
// own record, so the record is read again until it is the one that was asked.
func (s *Server) refuseRunning(ctx context.Context) error {
	var asked Endpoint
	for {
		existing, err := ReadEndpoint(s.endpointPath)
		if err != nil || *existing == asked {
			return nil
		}
		if existing.PID == s.pid || !ProcessAlive(existing.PID) {
			return nil
		}
		if answers(ctx, *existing) {
			return clientDomain.NewUserError(fmt.Sprintf("nipa daemon already running (pid %d, port %d)", existing.PID, existing.Port))
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		asked = *existing
	}
}

// answers reports whether a Nipa daemon answers a ping at ep with its token.
// A port nobody listens on, another program's, or another daemon's (which
// refuses the token) does not.
func answers(ctx context.Context, ep Endpoint) bool {
	if ep.Port <= 0 {
		return false
	}
	cc, err := grpc.NewClient(fmt.Sprintf("127.0.0.1:%d", ep.Port),
		grpc.WithTransportCredentials(insecure.NewCredentials()),
		grpc.WithPerRPCCredentials(endpointToken(ep.Token)))
	if err != nil {
		return false
	}
	defer func() { _ = cc.Close() }()
	ctx, cancel := context.WithTimeout(ctx, runningPingTimeout)
	defer cancel()
	client := daemonpb.NewNipaDaemonClient(cc)
	for try := 0; ; try++ {
		_, err = client.Ping(ctx, &daemonpb.PingRequest{})
		if err == nil {
			return true
		}
		// One dropped connection is not proof that nobody is there.
		if status.Code(err) != codes.Unavailable || try > 0 {
			return false
		}
		cc.ResetConnectBackoff()
		select {
		case <-ctx.Done():
			return false
		case <-time.After(200 * time.Millisecond):
		}
	}
}

// endpointToken sends the capability token of an endpoint with every call.
type endpointToken string

func (t endpointToken) GetRequestMetadata(context.Context, ...string) (map[string]string, error) {
	if t == "" {
		return nil, errors.New("no daemon token")
	}
	return map[string]string{TokenHeader: string(t)}, nil
}

func (endpointToken) RequireTransportSecurity() bool { return false }
