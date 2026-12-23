package git

import (
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"strings"
)

// masked is the marker of url.URL.Redacted.
const masked = "xxxxx"

// RepositoryUrl masks the password of an http(s) URL when it is printed, or its user name without a password, which
// GitHub accepts as a token.
type RepositoryUrl struct {
	raw    string
	parsed url.URL
}

// ParseRepositoryUrl takes a URL, an scp-like SSH address such as git@github.com:org/repo.git, or a local path.
func ParseRepositoryUrl(raw string) (RepositoryUrl, error) {
	if address, path, isScp := cutScp(raw); isScp {
		parsed := url.URL{Host: address, Path: path}
		if user, host, hasUser := strings.Cut(address, "@"); hasUser {
			parsed.User, parsed.Host = url.User(user), host
		}
		return RepositoryUrl{raw: raw, parsed: parsed}, nil
	}
	parsed, err := url.Parse(raw)
	if err != nil {
		// A url.Error repeats the URL with its userinfo.
		if urlErr, ok := errors.AsType[*url.Error](err); ok {
			err = urlErr.Err
		}
		return RepositoryUrl{}, fmt.Errorf("the repository URL is invalid: %w", err)
	}
	return RepositoryUrl{raw: raw, parsed: *parsed}, nil
}

// cutScp follows git, which reads an address without "://" as scp-like when a colon comes before the first slash.
func cutScp(raw string) (address, path string, ok bool) {
	if strings.Contains(raw, "://") {
		return "", "", false
	}
	address, path, ok = strings.Cut(raw, ":")
	return address, path, ok && address != "" && !strings.Contains(address, "/")
}

func (u RepositoryUrl) String() string {
	user := u.parsed.User
	if !u.http() || user == nil {
		return u.raw
	}
	if _, hasPassword := user.Password(); hasPassword {
		return u.parsed.Redacted()
	}
	tokenAsUser := u.parsed
	tokenAsUser.User = url.User(masked)
	return tokenAsUser.String()
}

func (u RepositoryUrl) GoString() string {
	return fmt.Sprintf("git.RepositoryUrl(%q)", u.String())
}

func (u RepositoryUrl) LogValue() slog.Value {
	return slog.StringValue(u.String())
}

func (u RepositoryUrl) Host() string {
	return u.parsed.Host
}

// Anonymous holds for an http(s) URL without userinfo, which git fetches without credentials.
func (u RepositoryUrl) Anonymous() bool {
	return u.http() && u.parsed.User == nil
}

func (u RepositoryUrl) http() bool {
	return u.parsed.Scheme == "https" || u.parsed.Scheme == "http"
}

// secrets are old/new pairs for a strings.Replacer that mask git's output as String masks the URL.
func (u RepositoryUrl) secrets() []string {
	user := u.parsed.User
	if !u.http() || user == nil {
		return nil
	}
	if password, hasPassword := user.Password(); hasPassword {
		return []string{password, masked}
	}
	return []string{user.String() + "@", masked + "@", user.Username() + "@", masked + "@"}
}
