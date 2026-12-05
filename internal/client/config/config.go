package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/nipalab/nipa/internal/obs"
)

// EnvDiffExternal names the environment variable holding an external diff
// command, mirroring git's GIT_EXTERNAL_DIFF.
const EnvDiffExternal = "NIPA_EXTERNAL_DIFF"

// EnvUploadWorkers names the environment variable pinning the number of
// concurrent chunk uploads. When unset, upload concurrency is tuned
// automatically within the client's bounds.
const EnvUploadWorkers = "NIPA_UPLOAD_WORKERS"

// EnvDownloadWorkers names the environment variable pinning the number of
// concurrent chunk downloads. When unset, download concurrency is tuned
// automatically within the client's bounds, independently of uploads.
const EnvDownloadWorkers = "NIPA_DOWNLOAD_WORKERS"

// EnvDownloadStallSeconds names the environment variable setting how many
// seconds a chunk download may receive nothing while other downloads are
// receiving before it is restarted on a fresh connection. When unset the
// client default (8 s) applies; 60 or more leaves only the absolute 60 s
// stall timeout.
const EnvDownloadStallSeconds = "NIPA_DOWNLOAD_STALL_SECONDS"

// EnvUploadWindowMiB names the environment variable overriding the size of a
// push upload window in MiB: the chunk data buffered before it is handed to
// the uploaders. When unset the client default applies.
const EnvUploadWindowMiB = "NIPA_UPLOAD_WINDOW_MIB"

// Bounds an upload window size is clamped to, in MiB.
const (
	MinUploadWindowMiB = 4
	MaxUploadWindowMiB = 256
)

// EnvTracing enables client tracing (1/true/on or "stdout" for the pretty
// human-readable exporter). Unset or false leaves the client on the no-op
// tracer.
const EnvTracing = "NIPA_TRACING"

// EnvTracingOTLPEndpoint overrides the OTLP gRPC collector endpoint.
const EnvTracingOTLPEndpoint = "NIPA_TRACING_OTLP_ENDPOINT"

// EnvTracingSampleRatio sets the trace sampling ratio in (0, 1].
const EnvTracingSampleRatio = "NIPA_TRACING_SAMPLE_RATIO"

// LLM environment overrides for --generate. NIPA_LLM_API_KEY holds the key
// itself; the config file only names the variable that holds it.
const (
	EnvLLMEndpoint = "NIPA_LLM_ENDPOINT"
	EnvLLMModel    = "NIPA_LLM_MODEL"
	EnvLLMAPIKey   = "NIPA_LLM_API_KEY"
)

// Config is the user configuration stored in ~/.config/nipa/config.json.
type Config struct {
	DiffExternal    string `json:"diffExternal,omitempty"`
	UploadWorkers   int    `json:"uploadWorkers,omitempty"`
	DownloadWorkers int    `json:"downloadWorkers,omitempty"`
	UploadWindowMiB int    `json:"uploadWindowMiB,omitempty"`
	// DownloadStallSeconds is the config file form of
	// NIPA_DOWNLOAD_STALL_SECONDS.
	DownloadStallSeconds int        `json:"downloadStallSeconds,omitempty"`
	SSHKeyPath           string     `json:"sshKeyPath,omitempty"`
	LLM                  *LLMConfig `json:"llm,omitempty"`
}

// LLMConfig points --generate at an OpenAI-compatible endpoint. APIKeyEnv
// names the environment variable holding the key; keys are never stored in
// the file.
type LLMConfig struct {
	Endpoint  string `json:"endpoint,omitempty"`
	Model     string `json:"model,omitempty"`
	APIKeyEnv string `json:"apiKeyEnv,omitempty"`
}

// LLMSettings is the resolved endpoint, model and key.
type LLMSettings struct {
	Endpoint string
	Model    string
	APIKey   string
}

// ResolveLLM merges the llm config block with the environment, which takes
// precedence. The key comes from NIPA_LLM_API_KEY, else from the variable
// named by apiKeyEnv. Empty fields mean generation is not configured.
func ResolveLLM() (LLMSettings, error) {
	cfg, err := Load()
	if err != nil {
		return LLMSettings{}, err
	}
	var out LLMSettings
	keyEnv := ""
	if cfg.LLM != nil {
		out.Endpoint = strings.TrimSpace(cfg.LLM.Endpoint)
		out.Model = strings.TrimSpace(cfg.LLM.Model)
		keyEnv = strings.TrimSpace(cfg.LLM.APIKeyEnv)
	}
	if v := strings.TrimSpace(os.Getenv(EnvLLMEndpoint)); v != "" {
		out.Endpoint = v
	}
	if v := strings.TrimSpace(os.Getenv(EnvLLMModel)); v != "" {
		out.Model = v
	}
	out.APIKey = strings.TrimSpace(os.Getenv(EnvLLMAPIKey))
	if out.APIKey == "" && keyEnv != "" {
		out.APIKey = strings.TrimSpace(os.Getenv(keyEnv))
	}
	return out, nil
}

// Path returns the user configuration file location.
func Path() (string, error) {
	dir, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "nipa", "config.json"), nil
}

// Load reads the user configuration. A missing file yields an empty config.
func Load() (Config, error) {
	path, err := Path()
	if err != nil {
		return Config{}, err
	}
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return Config{}, nil
		}
		return Config{}, err
	}
	var cfg Config
	if err := json.Unmarshal(data, &cfg); err != nil {
		return Config{}, fmt.Errorf("parse %s: %w", path, err)
	}
	return cfg, nil
}

// ResolveTracing builds the client tracing configuration from the environment.
// Tracing stays off unless NIPA_TRACING is set to a truthy value or "stdout".
func ResolveTracing() (obs.TracingConfig, error) {
	var cfg obs.TracingConfig
	switch strings.ToLower(strings.TrimSpace(os.Getenv(EnvTracing))) {
	case "", "0", "false", "off", "no":
		return cfg, nil
	case "stdout":
		cfg.Enabled = true
		cfg.Stdout = true
	default:
		cfg.Enabled = true
	}
	cfg.Endpoint = strings.TrimSpace(os.Getenv(EnvTracingOTLPEndpoint))
	if value := strings.TrimSpace(os.Getenv(EnvTracingSampleRatio)); value != "" {
		ratio, err := strconv.ParseFloat(value, 64)
		if err != nil {
			return cfg, fmt.Errorf("parse %s: %w", EnvTracingSampleRatio, err)
		}
		if ratio <= 0 || ratio > 1 {
			return cfg, fmt.Errorf("%s must be in (0, 1]", EnvTracingSampleRatio)
		}
		cfg.SampleRatio = ratio
	}
	return cfg, nil
}

// ResolveDiffExternal returns the configured external diff command, with the
// environment taking precedence over the user config.
func ResolveDiffExternal() (string, error) {
	if value := strings.TrimSpace(os.Getenv(EnvDiffExternal)); value != "" {
		return value, nil
	}
	cfg, err := Load()
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(cfg.DiffExternal), nil
}

// ResolveUploadWorkers returns the pinned upload worker count. The boolean is
// false when neither the environment nor the config file pins a value, in
// which case the client tunes concurrency automatically. The environment takes
// precedence over the user config.
func ResolveUploadWorkers() (int, bool, error) {
	return resolveWorkers(EnvUploadWorkers, func(cfg Config) int { return cfg.UploadWorkers })
}

// ResolveDownloadWorkers returns the pinned download worker count, resolved
// like ResolveUploadWorkers from NIPA_DOWNLOAD_WORKERS and downloadWorkers.
func ResolveDownloadWorkers() (int, bool, error) {
	return resolveWorkers(EnvDownloadWorkers, func(cfg Config) int { return cfg.DownloadWorkers })
}

// ResolveDownloadStallSeconds returns the configured early-restart threshold
// for stalled downloads in seconds, from NIPA_DOWNLOAD_STALL_SECONDS or else
// downloadStallSeconds. The boolean is false when neither sets one, in which
// case the client default applies.
func ResolveDownloadStallSeconds() (int, bool, error) {
	return resolveWorkers(EnvDownloadStallSeconds, func(cfg Config) int { return cfg.DownloadStallSeconds })
}

// resolveWorkers reads a positive integer (a worker count, or seconds) from
// env, else from the user config; the client clamps it to its own bounds.
func resolveWorkers(env string, fromConfig func(Config) int) (int, bool, error) {
	if value := strings.TrimSpace(os.Getenv(env)); value != "" {
		workers, err := strconv.Atoi(value)
		if err != nil {
			return 0, false, fmt.Errorf("parse %s: %w", env, err)
		}
		if workers <= 0 {
			return 0, false, fmt.Errorf("%s must be a positive integer", env)
		}
		return workers, true, nil
	}
	cfg, err := Load()
	if err != nil {
		return 0, false, err
	}
	if workers := fromConfig(cfg); workers > 0 {
		return workers, true, nil
	}
	return 0, false, nil
}

// ResolveUploadWindowMiB returns the configured upload window size in MiB,
// clamped to [MinUploadWindowMiB, MaxUploadWindowMiB]. The boolean is false
// when neither the environment nor the config file sets one, in which case the
// client default applies. The environment takes precedence over the user
// config.
func ResolveUploadWindowMiB() (int, bool, error) {
	if value := strings.TrimSpace(os.Getenv(EnvUploadWindowMiB)); value != "" {
		mib, err := strconv.Atoi(value)
		if err != nil {
			return 0, false, fmt.Errorf("parse %s: %w", EnvUploadWindowMiB, err)
		}
		if mib <= 0 {
			return 0, false, fmt.Errorf("%s must be a positive integer", EnvUploadWindowMiB)
		}
		return clampUploadWindowMiB(mib), true, nil
	}
	cfg, err := Load()
	if err != nil {
		return 0, false, err
	}
	if cfg.UploadWindowMiB > 0 {
		return clampUploadWindowMiB(cfg.UploadWindowMiB), true, nil
	}
	return 0, false, nil
}

func clampUploadWindowMiB(mib int) int {
	return min(max(mib, MinUploadWindowMiB), MaxUploadWindowMiB)
}

// SetUploadWorkers pins the upload worker count in the user configuration; 0
// removes the pin so concurrency is tuned automatically. Other keys are kept.
func SetUploadWorkers(workers int) error {
	return setWorkers("uploadWorkers", "upload", workers)
}

// SetDownloadWorkers pins the download worker count in the user configuration
// (downloadWorkers, read by ResolveDownloadWorkers); 0 removes the pin so
// concurrency is tuned automatically. Other keys are kept.
func SetDownloadWorkers(workers int) error {
	return setWorkers("downloadWorkers", "download", workers)
}

func setWorkers(key, direction string, workers int) error {
	if workers < 0 {
		return fmt.Errorf("%s workers must not be negative", direction)
	}
	return update(func(raw map[string]json.RawMessage) error {
		if workers == 0 {
			delete(raw, key)
		} else {
			raw[key] = json.RawMessage(strconv.Itoa(workers))
		}
		return nil
	})
}

// SetLLM stores the generation endpoint and model, keeping apiKeyEnv and
// every other key. Both empty removes them. A key is never written here.
func SetLLM(endpoint, model string) error {
	endpoint, model = strings.TrimSpace(endpoint), strings.TrimSpace(model)
	if endpoint != "" {
		u, err := url.Parse(endpoint)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			return fmt.Errorf("the endpoint must be an http(s) URL such as http://localhost:11434/v1")
		}
	}
	return update(func(raw map[string]json.RawMessage) error {
		block := LLMConfig{}
		if data, ok := raw["llm"]; ok {
			if err := json.Unmarshal(data, &block); err != nil {
				return fmt.Errorf("parse llm: %w", err)
			}
		}
		block.Endpoint, block.Model = endpoint, model
		if block == (LLMConfig{}) {
			delete(raw, "llm")
			return nil
		}
		data, err := json.Marshal(block)
		if err != nil {
			return err
		}
		raw["llm"] = data
		return nil
	})
}

func update(edit func(raw map[string]json.RawMessage) error) error {
	path, err := Path()
	if err != nil {
		return err
	}
	raw := map[string]json.RawMessage{}
	data, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if len(data) > 0 {
		if err := json.Unmarshal(data, &raw); err != nil {
			return fmt.Errorf("parse %s: %w", path, err)
		}
	}
	if raw == nil {
		raw = map[string]json.RawMessage{}
	}
	if err := edit(raw); err != nil {
		return err
	}
	out, err := json.MarshalIndent(raw, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".config-*.json")
	if err != nil {
		return err
	}
	if _, err := tmp.Write(append(out, '\n')); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmp.Name())
		return err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmp.Name())
		return err
	}
	return os.Rename(tmp.Name(), path)
}
