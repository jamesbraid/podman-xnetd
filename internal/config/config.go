// SPDX-License-Identifier: Apache-2.0

// Package config loads the xnetd TOML config with strict decoding.
package config

import (
	"errors"
	"fmt"
	"log"
	"os"
	"os/user"
	"strconv"

	"github.com/pelletier/go-toml/v2"
)

type Config struct {
	Users      map[string][]string `toml:"users"`
	Paths      PathsConfig         `toml:"paths"`
	Libnetwork LibnetworkConfig    `toml:"libnetwork"`
	Runtime    RuntimeConfig       `toml:"runtime"`
}
type PathsConfig struct {
	Netavark string `toml:"netavark"`
	Aardvark string `toml:"aardvark"`
}
type LibnetworkConfig struct {
	NetworkConfigDir string `toml:"network_config_dir"`
	NetworkRunDir    string `toml:"network_run_dir"`
}
type RuntimeConfig struct {
	StateDir string `toml:"state_dir"`
	Socket   string `toml:"socket"`
}

func Load(path string) (*Config, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	dec := toml.NewDecoder(f)
	dec.DisallowUnknownFields()
	var c Config
	if err := dec.Decode(&c); err != nil {
		if sme, ok := err.(*toml.StrictMissingError); ok {
			var msg string
			for _, e := range sme.Errors {
				key := e.Key()
				if len(key) > 0 {
					if msg != "" {
						msg += ", "
					}
					msg += key[0]
				}
			}
			if msg != "" {
				return nil, fmt.Errorf("config %s: unknown fields: %s", path, msg)
			}
		}
		return nil, fmt.Errorf("config %s: %w", path, err)
	}
	return &c, nil
}

type Policy map[int]map[string]bool

func (c *Config) ResolvePolicy() (Policy, error) {
	policy := make(Policy)
	for name, allowed := range c.Users {
		u, err := user.Lookup(name)
		var missing user.UnknownUserError
		if errors.As(err, &missing) {
			log.Printf("xnetd: skipping unknown user %q", name)
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("resolve allowed user %q: %w", name, err)
		}
		uid, err := strconv.Atoi(u.Uid)
		if err != nil {
			return nil, err
		}
		if _, ok := policy[uid]; ok {
			return nil, fmt.Errorf("duplicate allowed uid %d", uid)
		}
		policy[uid] = make(map[string]bool)
		for _, network := range allowed {
			if network == "" {
				return nil, fmt.Errorf("empty network for %q", name)
			}
			policy[uid][network] = true
		}
	}
	return policy, nil
}

func (p Policy) Permits(uid int, networks []string) bool {
	if len(networks) == 0 {
		return false
	}
	for _, n := range networks {
		if !p[uid][n] {
			return false
		}
	}
	return true
}
