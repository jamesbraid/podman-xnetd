// SPDX-License-Identifier: Apache-2.0

// Package config loads the xnetd TOML config with strict decoding.
package config

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"os/user"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/pelletier/go-toml/v2"
	"golang.org/x/sys/unix"
)

type Config struct {
	Users      map[string][]string `toml:"users"`
	UsersDir   string              `toml:"users_dir"`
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

func accountUID(name string) (int, error) {
	u, err := user.Lookup(name)
	if err != nil {
		return 0, err
	}
	return strconv.Atoi(u.Uid)
}

func grants(names []string) (map[string]bool, error) {
	networks := make(map[string]bool, len(names))
	for _, network := range names {
		if network == "" {
			return nil, errors.New("empty network")
		}
		networks[network] = true
	}
	return networks, nil
}

func (c *Config) ResolvePolicy() (Policy, error) {
	policy := make(Policy)
	for name, allowed := range c.Users {
		uid, err := accountUID(name)
		var missing user.UnknownUserError
		if errors.As(err, &missing) {
			log.Printf("xnetd: skipping unknown user %q", name)
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("resolve allowed user %q: %w", name, err)
		}
		if _, ok := policy[uid]; ok {
			return nil, fmt.Errorf("duplicate allowed uid %d", uid)
		}
		policy[uid], err = grants(allowed)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", name, err)
		}
	}
	if c.UsersDir != "" {
		if err := loadDirectory(c.UsersDir, policy); err != nil {
			return nil, fmt.Errorf("users_dir %s: %w", c.UsersDir, err)
		}
	}
	return policy, nil
}

func loadDirectory(path string, policy Policy) error {
	if !filepath.IsAbs(path) {
		return errors.New("expected an absolute path")
	}
	dir, err := os.OpenFile(filepath.Clean(path), os.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW, 0)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer dir.Close()
	if err := checkGrantPath(dir, unix.S_IFDIR); err != nil {
		return err
	}
	names, err := dir.Readdirnames(-1)
	if err != nil {
		return err
	}
	seen := make(map[int]bool)
	for _, file := range names {
		name, ok := strings.CutSuffix(file, ".toml")
		if !ok {
			continue
		}
		uid, err := accountUID(name)
		var missing user.UnknownUserError
		if errors.As(err, &missing) {
			log.Printf("xnetd: skipping %q: %v", file, err)
			continue
		}
		if err != nil {
			return fmt.Errorf("resolve allowed user %q: %w", name, err)
		}
		// A broken duplicate must not leave the other grant active.
		if _, exists := policy[uid]; exists || seen[uid] {
			log.Printf("xnetd: duplicate uid %d in %q, denying new attachments", uid, file)
			seen[uid] = true
			delete(policy, uid)
			continue
		}
		seen[uid] = true
		networks, err := readGrant(dir, file)
		if err != nil {
			log.Printf("xnetd: skipping %q: %v", file, err)
			continue
		}
		policy[uid] = networks
	}
	return nil
}

func checkGrantPath(f *os.File, kind uint32) error {
	var st unix.Stat_t
	if err := unix.Fstat(int(f.Fd()), &st); err != nil {
		return err
	}
	if st.Mode&unix.S_IFMT != kind {
		return errors.New("unexpected file type")
	}
	if int(st.Uid) != os.Geteuid() || st.Mode&0022 != 0 {
		return errors.New("wrong owner or writable by group or others")
	}
	return nil
}

func readGrant(dir *os.File, name string) (map[string]bool, error) {
	fd, err := unix.Openat(int(dir.Fd()), name, unix.O_RDONLY|unix.O_CLOEXEC|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	f := os.NewFile(uintptr(fd), name)
	defer f.Close()
	if err := checkGrantPath(f, unix.S_IFREG); err != nil {
		return nil, err
	}
	const maxSize = 64 << 10
	data, err := io.ReadAll(io.LimitReader(f, maxSize+1))
	if err != nil {
		return nil, err
	}
	if len(data) > maxSize {
		return nil, errors.New("grant exceeds 64 KiB")
	}
	var file struct {
		Networks []string `toml:"networks"`
	}
	dec := toml.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&file); err != nil {
		return nil, err
	}
	if file.Networks == nil {
		return nil, errors.New("missing networks")
	}
	return grants(file.Networks)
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
