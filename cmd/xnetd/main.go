// SPDX-License-Identifier: Apache-2.0
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"maps"
	"net"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"sync"
	"syscall"

	"github.com/jamesbraid/podman-xnetd/internal/attach"
	"github.com/jamesbraid/podman-xnetd/internal/auth"
	"github.com/jamesbraid/podman-xnetd/internal/config"
	"github.com/jamesbraid/podman-xnetd/internal/neighbor"
	"github.com/jamesbraid/podman-xnetd/internal/proto"
	"github.com/jamesbraid/podman-xnetd/internal/reconcile"
	"github.com/jamesbraid/podman-xnetd/internal/systemd"
	"go.podman.io/common/libnetwork/types"
	"golang.org/x/sys/unix"
)

var version = "dev"

func main() { os.Exit(run(os.Args[1:], os.Stdout)) }

func run(args []string, stdout io.Writer) int {
	fs := flag.NewFlagSet("xnetd", flag.ContinueOnError)
	fs.SetOutput(stdout)
	cfgPath := fs.String("config", "/etc/xnetd/config.toml", "config path")
	showVersion := fs.Bool("version", false, "print version and exit")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if *showVersion {
		fmt.Fprintln(stdout, version)
		return 0
	}
	return serve(*cfgPath)
}

type attachmentBackend interface {
	HasLease(proto.Request) (bool, error)
	Attach(proto.Request) (map[string]types.StatusBlock, error)
	PinNetns(int, string) (string, error)
	Detach(proto.Request) error
	UnpinNetns(string) error
}

type server struct {
	plugin   *pluginBroker
	att      attachmentBackend
	locks    *cidLocks
	stateDir string
	mu       sync.RWMutex
	allowed  config.Policy
}

func (s *server) setAllowed(m config.Policy) { s.mu.Lock(); s.allowed = m; s.mu.Unlock() }
func (s *server) allowedSet() config.Policy  { s.mu.RLock(); defer s.mu.RUnlock(); return s.allowed }

func (s *server) reload(cfgPath string) {
	cfg, err := config.Load(cfgPath)
	if err != nil {
		log.Printf("xnetd: reload load: %v", err)
		return
	}
	uids, err := cfg.ResolvePolicy()
	if err != nil {
		log.Printf("xnetd: reload uids: %v", err)
		return
	}
	s.setAllowed(uids)
	log.Printf("xnetd: reloaded allowlist (%d uids)", len(uids))
}

func serve(cfgPath string) int {
	cfg, err := config.Load(cfgPath)
	if err != nil {
		log.Printf("xnetd: load config: %v", err)
		return 1
	}
	uids, err := cfg.ResolvePolicy()
	if err != nil {
		log.Printf("xnetd: resolve uids: %v", err)
		return 1
	}
	att, err := attach.New(cfg)
	if err != nil {
		log.Printf("xnetd: attacher: %v", err)
		return 1
	}
	if err := reconcile.Reconcile(att, cfg.Runtime.StateDir); err != nil {
		log.Printf("xnetd: reconcile: %v", err)
	}
	plugin := &pluginBroker{
		backend: att, stateDir: cfg.Runtime.StateDir, locks: newCidLocks(),
		namespaces: linuxPluginNamespaces{}, announce: announce,
	}
	if err := plugin.recover(); err != nil {
		log.Printf("xnetd: plugin recovery: %v", err)
	}
	ln, err := systemd.ListenerOrNil()
	if err != nil {
		log.Printf("xnetd: activation: %v", err)
		return 1
	}
	if ln == nil {
		ln, err = net.Listen("unix", cfg.Runtime.Socket)
		if err != nil {
			log.Printf("xnetd: listen %s: %v", cfg.Runtime.Socket, err)
			return 1
		}
		if err := os.Chmod(cfg.Runtime.Socket, 0o666); err != nil {
			log.Printf("xnetd: chmod: %v", err)
			return 1
		}
	}
	srv := &server{plugin: plugin, att: att, locks: newCidLocks(), stateDir: cfg.Runtime.StateDir}
	srv.setAllowed(uids)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go systemd.WatchdogLoop(ctx)
	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, syscall.SIGHUP, syscall.SIGTERM, syscall.SIGINT)
	go func() {
		for sig := range sigCh {
			switch sig {
			case syscall.SIGHUP:
				srv.reload(cfgPath)
			case syscall.SIGTERM, syscall.SIGINT:
				signal.Stop(sigCh)
				cancel()
				_ = ln.Close()
				return
			}
		}
	}()
	systemd.NotifyReady()
	log.Printf("xnetd: listening")
	for {
		conn, err := ln.Accept()
		if err != nil {
			select {
			case <-ctx.Done():
				return 0
			default:
				log.Printf("xnetd: accept: %v", err)
				return 1
			}
		}
		uc, ok := conn.(*net.UnixConn)
		if !ok {
			_ = conn.Close()
			continue
		}
		go srv.handleConn(uc)
	}
}

func (s *server) handleConn(conn *net.UnixConn) {
	defer conn.Close()
	uid, err := auth.PeerUID(conn)
	if err != nil {
		log.Printf("xnetd: peer uid: %v", err)
		return
	}
	if uid == 0 || !auth.Allowed(uid, s.allowedSet()) {
		log.Printf("xnetd: rejected uid %d", uid)
		_ = proto.WriteResponse(conn, proto.Response{OK: false, Error: "uid not allowed"})
		return
	}
	req, fd, err := proto.ReadRequest(conn)
	if fd >= 0 {
		defer unix.Close(fd)
	}
	if err != nil {
		log.Printf("xnetd: read request: %v", err)
		return
	}
	if err := proto.WriteResponse(conn, s.handleRequest(uid, req, fd)); err != nil {
		log.Printf("xnetd: write response: %v", err)
	}
}

func (s *server) handleRequest(uid int, req proto.Request, fd int) proto.Response {
	if !auth.ValidID(req.ContainerID) {
		return proto.Response{Error: "invalid container ID"}
	}
	if !auth.ValidName(req.ContainerName) {
		return proto.Response{Error: "invalid container name"}
	}
	if req.Action == "plugin-setup" || req.Action == "plugin-teardown" {
		if s.plugin == nil {
			return proto.Response{Error: "plugin unavailable"}
		}
		return s.plugin.handle(s.allowedSet, uid, req, fd)
	}
	defer s.locks.acquire(req.ContainerID)()
	allowed := s.allowedSet()
	if !auth.Allowed(uid, allowed) {
		return proto.Response{Error: "uid not allowed"}
	}
	cfg, found, err := reconcile.ReadAttachCfg(s.stateDir, req.ContainerID)
	if err != nil {
		return proto.Response{Error: "cannot read attachment"}
	}
	if found && !s.owns(uid, req, cfg, allowed) {
		return proto.Response{Error: "attachment owner mismatch"}
	}
	switch req.Action {
	case "attach":
		if !allowed.Permits(uid, req.Networks) {
			return proto.Response{Error: "network not allowed"}
		}
		if req.RootfsPath != "" {
			return proto.Response{Error: "upgrade OCI hook"}
		}
		owner, err := auth.NamespaceOwner(fd)
		if err != nil {
			return proto.Response{Error: err.Error()}
		}
		if owner != uid {
			return proto.Response{Error: "network namespace owner mismatch"}
		}
		return s.doAttach(uid, req, fd)
	case "detach":
		if !found {
			return proto.Response{Error: "unknown attachment"}
		}
		if cfg.OwnerUID == nil {
			cfg.OwnerUID = &uid
			if err := reconcile.WriteAttachCfg(s.stateDir, req.ContainerID, cfg); err != nil {
				return proto.Response{Error: "persist legacy owner: " + err.Error()}
			}
		}
		return s.doDetach(req)
	default:
		return proto.Response{Error: "unknown action"}
	}
}

func (s *server) doAttach(uid int, req proto.Request, fd int) proto.Response {
	process, err := reconcile.IdentifyProcess(req.Pid, fd)
	if err != nil {
		return proto.Response{Error: "identify process: " + err.Error()}
	}
	cid := req.ContainerID
	free, err := reconcile.RecoverAttachment(s.att, s.stateDir, cid)
	if err != nil {
		return proto.Response{Error: "recover previous attach: " + err.Error()}
	}
	if !free {
		cfg, _, err := reconcile.ReadAttachCfg(s.stateDir, cid)
		if err != nil {
			return proto.Response{Error: err.Error()}
		}
		if cfg.Phase == reconcile.Attached && cfg.Process != nil && *cfg.Process == process &&
			cfg.Name == req.ContainerName && slices.Equal(cfg.Networks, req.Networks) &&
			maps.EqualFunc(cfg.StaticIPs, req.StaticIPs, slices.Equal[[]string]) {
			return proto.Response{OK: true, ResolvConf: cfg.ResolvConf}
		}
		return proto.Response{Error: "container already has an attachment"}
	}
	cfg := reconcile.AttachCfg{
		OwnerUID:  &uid,
		Networks:  req.Networks,
		StaticIPs: req.StaticIPs,
		Name:      req.ContainerName,
		Process:   &process,
		Phase:     reconcile.Pinning,
	}
	if err := reconcile.WriteAttachCfg(s.stateDir, cid, cfg); err != nil {
		return proto.Response{Error: "persist attach intent: " + err.Error()}
	}
	rollback := func(err error) proto.Response {
		cleanupErr := reconcile.Cleanup(s.att, s.stateDir, cid)
		return proto.Response{Error: errors.Join(err, cleanupErr).Error()}
	}
	netnsPath, err := s.att.PinNetns(fd, cid)
	if err != nil {
		return rollback(fmt.Errorf("pin netns: %w", err))
	}
	cfg.Phase = reconcile.SettingUp
	if err := reconcile.WriteAttachCfg(s.stateDir, cid, cfg); err != nil {
		return rollback(fmt.Errorf("persist setup intent: %w", err))
	}
	status, err := s.att.Attach(req)
	if err != nil {
		attachErr := fmt.Errorf("attach: %w", err)
		held, checkErr := s.att.HasLease(req)
		if checkErr != nil {
			return proto.Response{Error: errors.Join(attachErr, checkErr).Error()}
		}
		if held {
			return rollback(attachErr)
		}
		cfg.Phase = reconcile.Detached
		if writeErr := reconcile.WriteAttachCfg(s.stateDir, cid, cfg); writeErr != nil {
			return proto.Response{Error: errors.Join(attachErr, writeErr).Error()}
		}
		return rollback(attachErr)
	}
	cfg.Phase = reconcile.Attached
	cfg.ResolvConf = string(attach.RenderResolvConf(status))
	if err := reconcile.WriteAttachCfg(s.stateDir, cid, cfg); err != nil {
		return rollback(fmt.Errorf("persist completed attach: %w", err))
	}
	announce(netnsPath, status)
	return proto.Response{OK: true, ResolvConf: cfg.ResolvConf}
}

func (s *server) doDetach(req proto.Request) proto.Response {
	if err := reconcile.Poststop(s.att, s.stateDir, req.ContainerID); err != nil {
		return proto.Response{Error: err.Error()}
	}
	return proto.Response{OK: true}
}

func announce(netnsPath string, status map[string]types.StatusBlock) {
	for _, sb := range status {
		for ifaceName, iface := range sb.Interfaces {
			var addrs []net.IP
			for _, sn := range iface.Subnets {
				if sn.IPNet.IP != nil {
					addrs = append(addrs, sn.IPNet.IP)
				}
			}
			if len(addrs) == 0 {
				continue
			}
			if err := neighbor.Announce(netnsPath, ifaceName, addrs, net.HardwareAddr(iface.MacAddress)); err != nil {
				log.Printf("xnetd: announce %s: %v", ifaceName, err)
			}
		}
	}
}

func (s *server) owns(uid int, req proto.Request, cfg reconcile.AttachCfg, allowed config.Policy) bool {
	if cfg.OwnerUID != nil {
		return uid == *cfg.OwnerUID
	}
	// A legacy record has no UID. Its pin still identifies the account.
	if req.Action != "detach" || !allowed.Permits(uid, cfg.Networks) {
		return false
	}
	path := filepath.Join(s.stateDir, "netns", req.ContainerID)
	fd, err := unix.Open(path, unix.O_RDONLY|unix.O_CLOEXEC|unix.O_NOFOLLOW, 0)
	if err != nil {
		return false
	}
	defer unix.Close(fd)
	owner, err := auth.NamespaceOwner(fd)
	return err == nil && uid == owner
}
