package config

import (
	"fmt"
	"os"
	"strings"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/anshulforyou/skywatch/internal/rules"
	"github.com/anshulforyou/skywatch/internal/watch"
)

type Config struct {
	// RPCURLEnv names the environment variable holding the RPC endpoint. The URL
	// itself is deliberately not a config field: provider URLs carry API keys, and
	// this file is meant to be committed.
	RPCURLEnv string `yaml:"rpc_url_env"`

	PollInterval string `yaml:"poll_interval"`
	StateDir     string `yaml:"state_dir"`

	// ConfirmationDepth backs the snapshot off from the chain head. Reading at the
	// tip means a reorg can present a change that later un-happens, and a monitor
	// that pages on reorged state loses trust fast.
	ConfirmationDepth uint64 `yaml:"confirmation_depth"`

	Targets []Target     `yaml:"targets"`
	Rules   []rules.Rule `yaml:"rules"`
}

type Target struct {
	Kind    string `yaml:"kind"`
	Name    string `yaml:"name"`
	Address string `yaml:"address"`
	Note    string `yaml:"note,omitempty"`

	// RoleWatch lists addresses whose allocator/sentinel status should be checked.
	// Required because those are mappings with no enumeration: the chain cannot
	// tell you who the allocators are, only whether a given address is one.
	RoleWatch []string `yaml:"role_watch,omitempty"`

	CapIDs []CapID `yaml:"cap_ids,omitempty"`
}

type CapID struct {
	ID    string `yaml:"id"`
	Label string `yaml:"label,omitempty"`
}

func Load(path string) (*Config, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read config: %w", err)
	}

	var c Config
	dec := yaml.NewDecoder(strings.NewReader(string(raw)))
	dec.KnownFields(true) // a typo'd key should fail loudly, not be silently ignored
	if err := dec.Decode(&c); err != nil {
		return nil, fmt.Errorf("parse config %s: %w", path, err)
	}

	if c.RPCURLEnv == "" {
		c.RPCURLEnv = "SKYWATCH_RPC_URL"
	}
	if c.StateDir == "" {
		c.StateDir = "./state"
	}
	if c.PollInterval == "" {
		c.PollInterval = "60s"
	}
	if len(c.Targets) == 0 {
		return nil, fmt.Errorf("config %s: no targets defined", path)
	}

	seen := map[string]string{}
	for i, t := range c.Targets {
		if t.Name == "" {
			return nil, fmt.Errorf("config: target %d has no name", i)
		}
		if prev, dup := seen[t.Name]; dup {
			return nil, fmt.Errorf("config: duplicate target name %q (already used for %s)", t.Name, prev)
		}
		seen[t.Name] = t.Address

		switch t.Kind {
		case watch.KindSafe, watch.KindMorphoVaultV2:
		case "":
			return nil, fmt.Errorf("config: target %q has no kind", t.Name)
		default:
			return nil, fmt.Errorf("config: target %q has unknown kind %q", t.Name, t.Kind)
		}
	}

	return &c, nil
}

func (c *Config) Interval() (time.Duration, error) {
	d, err := time.ParseDuration(c.PollInterval)
	if err != nil {
		return 0, fmt.Errorf("poll_interval %q: %w", c.PollInterval, err)
	}
	if d < time.Second {
		return 0, fmt.Errorf("poll_interval %q is too small", c.PollInterval)
	}
	return d, nil
}

func (c *Config) RPCURL() (string, error) {
	url := os.Getenv(c.RPCURLEnv)
	if strings.TrimSpace(url) == "" {
		return "", fmt.Errorf("environment variable %s is not set: export it with your RPC endpoint", c.RPCURLEnv)
	}
	return url, nil
}
