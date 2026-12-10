package github

import (
	"cmp"
	"context"
	"fmt"
	"io"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/meshcloud/meshstack-cli/client/http"
	"github.com/meshcloud/meshstack-cli/client/types/xurl"

	"github.com/meshcloud/building-block-runner/v2/internal/executor"
)

const tokenRenewal = 5 * time.Minute

type client struct {
	http.AuthorizedClient

	baseUrl xurl.URL
}

func newClient(baseUrl xurl.URL, auth http.Authorization) client {
	return client{executor.NewHttpClient().WithAuthorization(auth), baseUrl}
}

// DoRequest resolves path against the base URL of the GitHub API. JoinPath expects an escaped path.
func (c client) DoRequest(ctx context.Context, method string, path *url.URL, options ...http.RequestOption) (io.ReadCloser, error) {
	return c.AuthorizedClient.DoRequest(ctx, method, c.baseUrl.JoinPath(path.EscapedPath()), append(options,
		http.WithoutRedirects(),
		http.WithHeader("Accept", "application/vnd.github+json"),
		http.WithHeader("X-Github-Api-Version", "2022-11-28"),
		http.WithContentType("application/json"),
	)...)
}

func apiPath(elem ...string) *url.URL {
	return (&url.URL{}).JoinPath(elem...)
}

func parseBaseUrl(baseUrl string) (xurl.URL, error) {
	var parsed xurl.URL
	if err := parsed.UnmarshalText([]byte(strings.TrimSpace(baseUrl))); err != nil {
		return xurl.URL{}, fmt.Errorf("GitHub base URL %q: %w", baseUrl, err)
	}
	return parsed, nil
}

// appKey signs a new App JWT for each request, because GitHub accepts one for at most 10 minutes.
type appKey struct {
	id, pem string
}

func (k appKey) GetBearerToken(context.Context) (http.BearerToken, error) {
	jwt, err := appJwt(k.id, k.pem, time.Now())
	return http.BearerToken(jwt), err
}

func (k appKey) RefreshBearerToken(_ context.Context, rejected http.BearerToken) (http.BearerToken, error) {
	return rejected, nil
}

func (k appKey) String() string {
	return "the key of the GitHub App " + k.id
}

// installationToken is the token of the GitHub App installation, which expires after an hour.
type installationToken struct {
	appClient client
	repo      *url.URL
	token     http.BearerToken
	expires   time.Time
}

func newInstallationToken(ctx context.Context, appClient client, repo *url.URL) (*installationToken, error) {
	token := &installationToken{appClient: appClient, repo: repo}
	return token, token.renew(ctx)
}

func (t *installationToken) GetBearerToken(ctx context.Context) (http.BearerToken, error) {
	if time.Until(t.expires) < tokenRenewal {
		if err := t.renew(ctx); err != nil {
			return "", err
		}
	}
	return t.token, nil
}

func (t *installationToken) RefreshBearerToken(ctx context.Context, rejected http.BearerToken) (http.BearerToken, error) {
	if rejected == t.token {
		if err := t.renew(ctx); err != nil {
			return "", err
		}
	}
	return t.token, nil
}

func (t *installationToken) String() string {
	return "the installation token of the GitHub App in " + t.repo.String()
}

func (t *installationToken) renew(ctx context.Context) error {
	installation, err := http.UnmarshalJsonBody[struct {
		Id int64 `json:"id"`
	}](t.appClient.DoRequest(ctx, http.MethodGet, t.repo.JoinPath("installation")))
	if err != nil {
		return fmt.Errorf("find the GitHub App installation in %s: %w", t.repo, err)
	}
	token, err := http.UnmarshalJsonBody[struct {
		Token       string            `json:"token"`
		ExpiresAt   time.Time         `json:"expires_at"`
		Permissions map[string]string `json:"permissions"`
	}](t.appClient.DoRequest(ctx, http.MethodPost, apiPath("app", "installations", strconv.FormatInt(installation.Id, 10), "access_tokens")))
	if err != nil {
		return fmt.Errorf("create an installation token of the GitHub App: %w", err)
	}
	if token.Permissions["actions"] != "write" {
		return fmt.Errorf("the GitHub App needs the permission actions:write, but its installation has actions:%s", cmp.Or(token.Permissions["actions"], "none"))
	}
	t.token, t.expires = http.BearerToken(token.Token), token.ExpiresAt
	return nil
}
