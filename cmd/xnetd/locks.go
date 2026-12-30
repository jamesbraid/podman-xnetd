// SPDX-License-Identifier: Apache-2.0
package main

import "sync"

type cidLock struct {
	sync.Mutex
	users int
}

type cidLocks struct {
	mu sync.Mutex
	m  map[string]*cidLock
}

func newCidLocks() *cidLocks { return &cidLocks{m: map[string]*cidLock{}} }

func (c *cidLocks) get(cid string) *cidLock {
	c.mu.Lock()
	defer c.mu.Unlock()
	l := c.m[cid]
	if l == nil {
		l = &cidLock{}
		c.m[cid] = l
	}
	// Count waiters before they block so a later request uses the same lock.
	l.users++
	return l
}

func (c *cidLocks) put(cid string, l *cidLock) {
	c.mu.Lock()
	defer c.mu.Unlock()
	l.users--
	if l.users == 0 {
		delete(c.m, cid)
	}
}

func (c *cidLocks) acquire(key string) func() {
	l := c.get(key)
	l.Lock()
	return func() {
		l.Unlock()
		c.put(key, l)
	}
}
