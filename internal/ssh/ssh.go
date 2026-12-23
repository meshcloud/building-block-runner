// Package ssh writes the ssh client configuration of a run.
package ssh

import (
	"bytes"
	_ "embed"
	"encoding/pem"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"text/template"
)

const (
	privateKeyFile = "private_key"
	knownHostsFile = "known_hosts"
	configFile     = "ssh_config"
)

//go:embed ssh_config.tmpl
var configTmpl string

var configTemplate = template.Must(template.New(configFile).Funcs(template.FuncMap{"quote": configQuote}).Parse(configTmpl))

// Config is the ssh client configuration in Dir.
type Config struct {
	Dir        string
	PrivateKey string
	KnownHost  *KnownHost
	// SkipHostKeyValidation applies only with a PrivateKey.
	SkipHostKeyValidation bool
	// User applies only with a PrivateKey; empty leaves ssh's default.
	User string
}

type KnownHost struct {
	Host     string
	KeyType  string
	KeyValue string
}

type configValues struct {
	User            string
	IdentityFile    string
	KnownHostsFiles []string
	Insecure        bool
}

// Write creates Dir with the config, also without a key, so that its timeouts apply to every connection.
func (c Config) Write() error {
	if err := os.Mkdir(c.Dir, 0o700); err != nil {
		return err
	}
	var values configValues
	if c.PrivateKey != "" {
		if err := c.writeKeys(&values); err != nil {
			return err
		}
		values.User = c.User
		values.Insecure = c.SkipHostKeyValidation
	}
	values.KnownHostsFiles = append(values.KnownHostsFiles, systemKnownHostsFiles()...)
	return writeConfig(c.ConfigPath(), values)
}

func (c Config) ConfigPath() string {
	return filepath.Join(c.Dir, configFile)
}

// Command runs ssh with the config, as GIT_SSH_COMMAND expects it.
func (c Config) Command() string {
	return "ssh -F " + shellQuote(c.ConfigPath())
}

func (c Config) writeKeys(values *configValues) error {
	values.IdentityFile = filepath.Join(c.Dir, privateKeyFile)
	if err := os.WriteFile(values.IdentityFile, normalizedPrivateKey(c.PrivateKey), 0o600); err != nil {
		return err
	}
	if knownHost := c.KnownHost; knownHost != nil {
		knownHosts := filepath.Join(c.Dir, knownHostsFile)
		line := fmt.Sprintf("%s %s %s\n", knownHostsPatterns(knownHost.Host), knownHost.KeyType, knownHost.KeyValue)
		if err := os.WriteFile(knownHosts, []byte(line), 0o600); err != nil {
			return err
		}
		values.KnownHostsFiles = append(values.KnownHostsFiles, knownHosts)
	}
	return nil
}

// knownHostsPatterns writes a host:port as [host]:port, because OpenSSH matches only that form and runner v1 accepted both.
func knownHostsPatterns(hosts string) string {
	var patterns []string
	for host := range strings.SplitSeq(hosts, ",") {
		name, port, err := net.SplitHostPort(host)
		switch {
		case err != nil:
			patterns = append(patterns, host)
		case port == "22":
			patterns = append(patterns, name)
		default:
			patterns = append(patterns, "["+name+"]:"+port)
		}
	}
	return strings.Join(patterns, ",")
}

func writeConfig(path string, values configValues) error {
	var b bytes.Buffer
	if err := configTemplate.Execute(&b, values); err != nil {
		return err
	}
	return os.WriteFile(path, b.Bytes(), 0o600)
}

func systemKnownHostsFiles() []string {
	var files []string
	if env := os.Getenv("SSH_KNOWN_HOSTS"); env != "" {
		files = append(files, env)
	}
	if home, err := os.UserHomeDir(); err == nil {
		userKnownHosts := filepath.Join(home, ".ssh", "known_hosts")
		if _, err := os.Stat(userKnownHosts); err == nil {
			files = append(files, userKnownHosts)
		}
	}
	return files
}

func configQuote(arg string) (string, error) {
	if strings.ContainsAny(arg, "\"\n") {
		return "", errors.New("ssh_config argument contains a quote or newline")
	}
	arg = strings.ReplaceAll(arg, "%", "%%")
	if strings.ContainsAny(arg, " \t") {
		return `"` + arg + `"`, nil
	}
	return arg, nil
}

func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// normalizedPrivateKey re-encodes a PEM key, because ssh rejects an OpenSSH key with CRLF line endings
// or with text before its BEGIN line. It skips other blocks, such as the EC PARAMETERS before an EC key.
func normalizedPrivateKey(key string) []byte {
	for block, rest := pem.Decode([]byte(key)); block != nil; block, rest = pem.Decode(rest) {
		if strings.HasSuffix(block.Type, "PRIVATE KEY") {
			return pem.EncodeToMemory(block)
		}
	}
	return []byte(withTrailingNewline(key))
}

func withTrailingNewline(s string) string {
	if strings.HasSuffix(s, "\n") {
		return s
	}
	return s + "\n"
}
