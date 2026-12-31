// SPDX-License-Identifier: Apache-2.0
package attach

import (
	"errors"
	"os"
	"path/filepath"
	"time"

	"go.etcd.io/bbolt"
	"go.podman.io/common/libnetwork/types"
)

// Libnetwork can return an error before or after releasing a lease.
// Only inspect its per-network ID index, and leave all mutations to libnetwork.
func (a *Attacher) HasLease(req types.NetworkOptions) (bool, error) {
	path := filepath.Join(a.cfg.Libnetwork.NetworkRunDir, "ipam.db")
	db, err := bbolt.Open(path, 0600, &bbolt.Options{ReadOnly: true, Timeout: time.Second})
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	defer db.Close()
	found := false
	err = db.View(func(tx *bbolt.Tx) error {
		for name := range req.Networks {
			network := tx.Bucket([]byte(name))
			if network == nil {
				continue
			}
			ids := network.Bucket([]byte("ids"))
			if ids == nil {
				return errors.New("missing IPAM container index")
			}
			if ids.Get([]byte(req.ContainerID)) != nil {
				found = true
				break
			}
		}
		return nil
	})
	return found, err
}
