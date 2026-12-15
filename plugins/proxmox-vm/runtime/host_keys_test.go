package proxmoxvm

import (
	"crypto/ed25519"
	"strings"
	"testing"

	"golang.org/x/crypto/ssh"
)

func hostKey(t *testing.T, seed byte) ssh.PublicKey {
	t.Helper()
	key, err := ssh.NewPublicKey(ed25519.NewKeyFromSeed([]byte(strings.Repeat(string(rune(seed)), ed25519.SeedSize))).Public())
	if err != nil {
		t.Fatal(err)
	}
	return key
}

func TestOnlyTheHostKeysTheGuestAgentReportedAreAccepted(t *testing.T) {
	reported, other, impostor := hostKey(t, 'a'), hostKey(t, 'b'), hostKey(t, 'c')
	keys, err := parseHostKeys(string(ssh.MarshalAuthorizedKey(reported)) + string(ssh.MarshalAuthorizedKey(other)))
	if err != nil || len(keys) != 2 {
		t.Fatalf("host keys: %d %v", len(keys), err)
	}
	accept := knownHostKeys(keys)
	if accept("vm", nil, reported) != nil || accept("vm", nil, other) != nil {
		t.Fatal("a reported host key was refused")
	}
	if err := accept("vm", nil, impostor); err == nil || !strings.Contains(err.Error(), "does not match") {
		t.Fatalf("another server was accepted: %v", err)
	}
	if _, err := parseHostKeys("cat: /etc/ssh/ssh_host_*_key.pub: No such file or directory"); err == nil {
		t.Fatal("a machine without host keys was accepted")
	}
	if accept := knownHostKeys(nil); accept("vm", nil, reported) == nil {
		t.Fatal("a server was accepted without any reported host key")
	}
}

func TestATemplatePreparationKeepsTheHostKeyItFirstSaw(t *testing.T) {
	first, impostor := hostKey(t, 'a'), hostKey(t, 'b')
	accept := firstHostKey()
	if accept("vm", nil, first) != nil || accept("vm", nil, first) != nil {
		t.Fatal("the host key of the template machine was refused")
	}
	if err := accept("vm", nil, impostor); err == nil || !strings.Contains(err.Error(), "changed") {
		t.Fatalf("another server was accepted during the preparation: %v", err)
	}
}
