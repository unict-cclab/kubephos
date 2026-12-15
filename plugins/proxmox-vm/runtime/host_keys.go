package proxmoxvm

import (
	"bytes"
	"context"
	"errors"
	"net"
	"sync"
	"time"

	"golang.org/x/crypto/ssh"
)

// KubePhos connects over SSH only to the machine it means to reach. A machine of a topology
// reports its SSH host keys through its guest agent, over the authenticated Proxmox API,
// and only a server holding one of them is accepted: nobody on the network between
// KubePhos and the machine can pose as it.

// hostKeysCommand prints the public SSH host keys of a machine.
var hostKeysCommand = []string{"/bin/sh", "-c", "cat /etc/ssh/ssh_host_*_key.pub"}

// hostKeyRetry is how often a machine is asked again for host keys it has not made yet.
const hostKeyRetry = 2 * time.Second

// parseHostKeys reads public keys in the authorized_keys format, one a line.
func parseHostKeys(output string) ([]ssh.PublicKey, error) {
	var keys []ssh.PublicKey
	for rest := []byte(output); len(bytes.TrimSpace(rest)) > 0; {
		key, _, _, next, err := ssh.ParseAuthorizedKey(rest)
		if err != nil {
			break
		}
		keys = append(keys, key)
		rest = next
	}
	if len(keys) == 0 {
		return nil, errors.New("the machine reported no SSH host key")
	}
	return keys, nil
}

// guestHostKeys asks a machine for its SSH host keys through its guest agent, until it has
// made them at its first boot or the timeout ends.
func (c *client) guestHostKeys(ctx context.Context, node string, vmid int, timeout time.Duration) ([]ssh.PublicKey, error) {
	deadline := time.Now().Add(timeout)
	for {
		output, err := c.guestExec(ctx, node, vmid, hostKeysCommand)
		if err == nil {
			var keys []ssh.PublicKey
			if keys, err = parseHostKeys(output); err == nil {
				return keys, nil
			}
		}
		if time.Now().After(deadline) {
			return nil, errors.Join(errors.New("the SSH host keys of the machine are unavailable from its guest agent"), err)
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(hostKeyRetry):
		}
	}
}

// knownHostKeys accepts only a server presenting one of keys.
func knownHostKeys(keys []ssh.PublicKey) ssh.HostKeyCallback {
	return func(_ string, _ net.Addr, presented ssh.PublicKey) error {
		for _, key := range keys {
			if bytes.Equal(key.Marshal(), presented.Marshal()) {
				return nil
			}
		}
		return errors.New("the SSH host key of the machine does not match the one its guest agent reported")
	}
}

// firstHostKey accepts the key of the first connection, and only that key afterwards. A
// template is prepared from a cloud image that has no guest agent yet, so nothing else can
// tell its host key; once seen, no later connection of the preparation can switch it.
func firstHostKey() ssh.HostKeyCallback {
	var lock sync.Mutex
	var first []byte
	return func(_ string, _ net.Addr, presented ssh.PublicKey) error {
		lock.Lock()
		defer lock.Unlock()
		if first == nil {
			first = presented.Marshal()
			return nil
		}
		if !bytes.Equal(first, presented.Marshal()) {
			return errors.New("the SSH host key of the template machine changed during its preparation")
		}
		return nil
	}
}
