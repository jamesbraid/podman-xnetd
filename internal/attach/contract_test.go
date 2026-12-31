// SPDX-License-Identifier: Apache-2.0
package attach

import (
	"go.podman.io/common/libnetwork/types"

	"github.com/jamesbraid/podman-xnetd/internal/config"
)

var (
	_ func(*config.Config) (*Attacher, error)                                           = New
	_ func(*Attacher, string, types.SetupOptions) (map[string]types.StatusBlock, error) = (*Attacher).Setup
	_ func(*Attacher, string, types.TeardownOptions) error                              = (*Attacher).Teardown
)
