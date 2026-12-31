// SPDX-License-Identifier: Apache-2.0
package attach

import (
	"errors"
	"path/filepath"
	"testing"

	"go.etcd.io/bbolt"
	"go.podman.io/common/libnetwork/types"
)

type teardownFailure struct {
	types.ContainerNetwork
	err error
}

func (f teardownFailure) Teardown(string, types.TeardownOptions) error { return f.err }

func TestFailedTeardownChecksLease(t *testing.T) {
	cfg := testCfg()
	dir := t.TempDir()
	cfg.Libnetwork.NetworkRunDir = dir
	db, err := bbolt.Open(filepath.Join(dir, "ipam.db"), 0600, nil)
	if err != nil {
		t.Fatal(err)
	}
	err = db.Update(func(tx *bbolt.Tx) error {
		network, err := tx.CreateBucket([]byte("bridge"))
		if err != nil {
			return err
		}
		ids, err := network.CreateBucket([]byte("ids"))
		if err != nil {
			return err
		}
		return ids.Put([]byte("held"), []byte(`["10.0.0.5"]`))
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	a := &Attacher{cfg: cfg, iface: teardownFailure{err: errors.New("IPAM error: failed to find ip for subnet")}}
	req := types.TeardownOptions{NetworkOptions: types.NetworkOptions{ContainerID: "held", Networks: map[string]types.PerNetworkOptions{"other": {}, "bridge": {}}}}
	if err := a.Teardown("pin", req); err == nil {
		t.Fatal("ignored an active lease")
	}
	req.ContainerID = "released"
	if err := a.Teardown("pin", req); err != nil {
		t.Fatal(err)
	}
	a.iface = teardownFailure{err: errors.New("backend unavailable")}
	if err := a.Teardown("pin", req); err == nil {
		t.Fatal("ignored a backend error")
	}
}
