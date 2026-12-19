package externals

import (
	"fmt"
	"net/url"
	"strings"

	"github.com/nipalab/nipa/internal/domain"
)

// RefKind is the form an external URL is written in.
type RefKind int

const (
	// RefAbsolute is [scheme://]host[:port]/<org>/<project>[/<path>].
	RefAbsolute RefKind = iota
	// RefSameServer is /<org>/<project>[/<path>].
	RefSameServer
	// RefSameOrg is ../<project>[/<path>].
	RefSameOrg
)

// Ref is a parsed external URL, not yet resolved against the parent.
type Ref struct {
	Kind RefKind
	// Scheme is "http" or "https" when an absolute URL spelled one, else "".
	Scheme string
	// Host is host[:port] for an absolute URL, else "".
	Host string
	// Org is empty for RefSameOrg.
	Org     string
	Project string
	// Path is the normalized sparse prefix after the project, "" for none.
	Path string
}

// ParseRef classifies and checks an external URL without the parent.
func ParseRef(raw string) (Ref, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return Ref{}, fmt.Errorf("empty url")
	}
	if strings.ContainsAny(s, "?#\\") {
		return Ref{}, fmt.Errorf("invalid url %q: query, fragment and backslash are not allowed", raw)
	}
	switch {
	case strings.HasPrefix(s, "../"):
		project, path, err := splitProject(raw, s[len("../"):], false)
		if err != nil {
			return Ref{}, err
		}
		return Ref{Kind: RefSameOrg, Project: project, Path: path}, nil
	case strings.HasPrefix(s, "//"):
		return Ref{}, fmt.Errorf("invalid url %q: write host/org/project or https://host/org/project", raw)
	case strings.HasPrefix(s, "/"):
		org, rest, ok := strings.Cut(s[1:], "/")
		if !ok || !validName(org) {
			return Ref{}, fmt.Errorf("invalid url %q: expected /<org>/<project>[/<path>]", raw)
		}
		project, path, err := splitProject(raw, rest, true)
		if err != nil {
			return Ref{}, err
		}
		return Ref{Kind: RefSameServer, Org: org, Project: project, Path: path}, nil
	}
	ref := Ref{Kind: RefAbsolute}
	rest := s
	if scheme, after, ok := strings.Cut(s, "://"); ok {
		scheme = strings.ToLower(scheme)
		if scheme != "http" && scheme != "https" {
			return Ref{}, fmt.Errorf("invalid url %q: scheme must be http or https", raw)
		}
		ref.Scheme = scheme
		rest = after
	}
	host, rest, ok := strings.Cut(rest, "/")
	if !ok || host == "" || host == "." || host == ".." {
		return Ref{}, fmt.Errorf("invalid url %q: expected [scheme://]host[:port]/<org>/<project>[/<path>], /<org>/<project> or ../<project>", raw)
	}
	if u, err := url.Parse("//" + host); err != nil || u.Host != host || u.User != nil {
		return Ref{}, fmt.Errorf("invalid url %q: bad host %q", raw, host)
	}
	org, rest, ok := strings.Cut(rest, "/")
	if !ok || !validName(org) {
		return Ref{}, fmt.Errorf("invalid url %q: expected [scheme://]host[:port]/<org>/<project>[/<path>]", raw)
	}
	project, path, err := splitProject(raw, rest, true)
	if err != nil {
		return Ref{}, err
	}
	ref.Host, ref.Org, ref.Project, ref.Path = host, org, project, path
	return ref, nil
}

func splitProject(raw, rest string, withOrg bool) (string, string, error) {
	project, path, _ := strings.Cut(rest, "/")
	if !validName(project) {
		if withOrg {
			return "", "", fmt.Errorf("invalid url %q: missing project after the org", raw)
		}
		return "", "", fmt.Errorf("invalid url %q: expected ../<project>[/<path>]", raw)
	}
	if path == "" {
		return project, "", nil
	}
	p, err := domain.NormalizePathPrefix(path)
	if err != nil {
		return "", "", fmt.Errorf("invalid url %q: the path must not contain a .. segment", raw)
	}
	return project, p, nil
}

func validName(s string) bool {
	return s != "" && s != "." && s != ".." && !strings.ContainsAny(s, " \t")
}

// Resolved is an external URL resolved against its parent's URL. URL is the
// canonical clone URL (origin/org/project[/path]) that the client's
// ParseNipaUrl accepts; the other fields are its parts.
type Resolved struct {
	URL     string
	Origin  string // scheme://host[:port]
	Host    string // host[:port]
	Org     string
	Project string
	Path    string
}

// Resolve resolves an external URL against the parent working copy's clone
// URL (http(s)://host/org/project[/path]). A scheme-less absolute URL takes
// the parent's scheme, so a mirror reached over http keeps using http.
func Resolve(raw, parentURL string) (Resolved, error) {
	ref, err := ParseRef(raw)
	if err != nil {
		return Resolved{}, err
	}
	return ref.Resolve(parentURL)
}

// Resolve resolves r against the parent's clone URL (see Resolve).
func (r Ref) Resolve(parentURL string) (Resolved, error) {
	pu, err := url.Parse(strings.TrimSpace(parentURL))
	if err != nil || (pu.Scheme != "http" && pu.Scheme != "https") || pu.Host == "" {
		return Resolved{}, fmt.Errorf("invalid parent url %q: expected http(s)://host/org/project", parentURL)
	}
	parentOrg, _, _ := strings.Cut(strings.TrimPrefix(pu.Path, "/"), "/")
	scheme, host, org := pu.Scheme, pu.Host, r.Org
	switch r.Kind {
	case RefAbsolute:
		host = r.Host
		if r.Scheme != "" {
			scheme = r.Scheme
		}
	case RefSameOrg:
		if parentOrg == "" {
			return Resolved{}, fmt.Errorf("invalid parent url %q: no org to resolve ../%s against", parentURL, r.Project)
		}
		org = parentOrg
	}
	res := Resolved{
		Origin:  scheme + "://" + host,
		Host:    host,
		Org:     org,
		Project: r.Project,
		Path:    r.Path,
	}
	res.URL = res.Origin + "/" + org + "/" + r.Project
	if r.Path != "" {
		res.URL += "/" + r.Path
	}
	return res, nil
}

// Resolve resolves the entry's URL against the parent's clone URL.
func (e Entry) Resolve(parentURL string) (Resolved, error) {
	return Resolve(e.URL, parentURL)
}
