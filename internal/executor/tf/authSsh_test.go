package tf

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/pem"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/meshcloud/meshstack-cli/client"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/crypto/ssh"
)

func Test_SshKeys_NormalizesPrivateKey(t *testing.T) {
	_, privateKey, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)
	block, err := ssh.MarshalPrivateKey(privateKey, "")
	require.NoError(t, err)
	key := string(pem.EncodeToMemory(block))

	for name, test := range map[string]struct {
		stored   string
		expected string
	}{
		"clean":               {stored: key, expected: key},
		"crlf":                {stored: strings.ReplaceAll(key, "\n", "\r\n"), expected: key},
		"leading blank line":  {stored: "\n" + key, expected: key},
		"no trailing newline": {stored: strings.TrimSuffix(key, "\n"), expected: key},
		"not pem, kept as is": {stored: "not a key", expected: "not a key\n"},
		"after ec parameters": {stored: "-----BEGIN EC PARAMETERS-----\nBggqhkjOPQMBBw==\n-----END EC PARAMETERS-----\n" + key, expected: key},
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			var cfg sshConfig

			require.NoError(t, writeSshKeys(dir, &client.MeshBuildingBlockRunTerraformImplementation{SshPrivateKey: new(test.stored)}, &cfg))

			written, err := os.ReadFile(cfg.IdentityFile)
			require.NoError(t, err)
			assert.Equal(t, test.expected, string(written))
		})
	}
}

func Test_SshConfig_QuotesPathsAndEscapesTokens(t *testing.T) {
	for name, test := range map[string]struct {
		cfg      sshConfig
		expected string
	}{
		"known hosts": {
			cfg: sshConfig{IdentityFile: "/run dir/ssh/private_key", KnownHostsFiles: []string{"/run dir/ssh/known_hosts", "/home/100%/known_hosts"}},
			expected: "Host *\n  ConnectTimeout 30\n  ServerAliveInterval 15\n  ServerAliveCountMax 4\n  User git\n  IdentityFile \"/run dir/ssh/private_key\"\n  IdentitiesOnly yes\n" +
				"  UserKnownHostsFile \"/run dir/ssh/known_hosts\" /home/100%%/known_hosts\n  StrictHostKeyChecking yes\n",
		},
		"no known hosts": {
			cfg:      sshConfig{IdentityFile: "/ssh/private_key"},
			expected: "Host *\n  ConnectTimeout 30\n  ServerAliveInterval 15\n  ServerAliveCountMax 4\n  User git\n  IdentityFile /ssh/private_key\n  IdentitiesOnly yes\n  UserKnownHostsFile none\n  StrictHostKeyChecking yes\n",
		},
		"no key": {
			cfg:      sshConfig{KnownHostsFiles: []string{"/etc/ssh/ssh_known_hosts"}},
			expected: "Host *\n  ConnectTimeout 30\n  ServerAliveInterval 15\n  ServerAliveCountMax 4\n  UserKnownHostsFile /etc/ssh/ssh_known_hosts\n  StrictHostKeyChecking yes\n",
		},
		"insecure": {
			cfg:      sshConfig{IdentityFile: "/ssh/private_key", KnownHostsFiles: []string{"/ssh/known_hosts"}, Insecure: true},
			expected: "Host *\n  ConnectTimeout 30\n  ServerAliveInterval 15\n  ServerAliveCountMax 4\n  User git\n  IdentityFile /ssh/private_key\n  IdentitiesOnly yes\n  UserKnownHostsFile /dev/null\n  StrictHostKeyChecking no\n",
		},
	} {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), sshConfigFile)

			require.NoError(t, writeSshConfig(path, test.cfg))

			written, err := os.ReadFile(path)
			require.NoError(t, err)
			assert.Equal(t, test.expected, string(written))
		})
	}

	t.Run("refuses a path with a quote", func(t *testing.T) {
		err := writeSshConfig(filepath.Join(t.TempDir(), sshConfigFile), sshConfig{IdentityFile: `/a"b/private_key`})

		assert.ErrorContains(t, err, "ssh_config argument contains a quote or newline")
	})
}

func Test_KnownHostsPatterns_BracketsAPort(t *testing.T) {
	for hosts, expected := range map[string]string{
		"gitlab.example.com":                  "gitlab.example.com",
		"gitlab.example.com:2200":             "[gitlab.example.com]:2200",
		"[gitlab.example.com]:2200":           "[gitlab.example.com]:2200",
		"gitlab.example.com:22":               "gitlab.example.com",
		"gitlab.example.com:2200,10.0.0.1:22": "[gitlab.example.com]:2200,10.0.0.1",
		"::1":                                 "::1",
	} {
		assert.Equal(t, expected, knownHostsPatterns(hosts), hosts)
	}
}
