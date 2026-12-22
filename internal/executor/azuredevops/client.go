package azuredevops

import (
	"cmp"
	"context"
	"encoding/base64"
	"fmt"
	"net/url"
	"strconv"
	"strings"

	"github.com/meshcloud/meshstack-cli/client"
	"github.com/meshcloud/meshstack-cli/client/http"
	"github.com/meshcloud/meshstack-cli/client/types/xurl"

	"github.com/meshcloud/building-block-runner/v2/internal/executor"
)

const apiVersion = "7.1"

type azureDevOps struct {
	http    http.Client
	runs    *url.URL
	builds  *url.URL
	options []http.RequestOption
}

func newAzureDevOps(implementation client.MeshBuildingBlockRunAzureDevopsImplementation) (azureDevOps, error) {
	var baseUrl xurl.URL
	if err := baseUrl.UnmarshalText([]byte(strings.TrimSpace(implementation.AzureDevOpsBaseUrl))); err != nil {
		return azureDevOps{}, fmt.Errorf("the Azure DevOps base URL %q: %w", implementation.AzureDevOpsBaseUrl, err)
	}
	project := baseUrl.JoinPath(url.PathEscape(implementation.Organization), url.PathEscape(implementation.Project))
	// A pipeline run is a build with the same id, and only the Build API has its timeline and cancel.
	return azureDevOps{
		http:   executor.NewHttpClient(),
		runs:   project.JoinPath("_apis", "pipelines", url.PathEscape(implementation.PipelineId), "runs"),
		builds: project.JoinPath("_apis", "build", "builds"),
		options: []http.RequestOption{
			http.WithoutRedirects(),
			http.WithUrlQuery(map[string]string{"api-version": apiVersion}),
			http.WithHeader("Authorization", "Basic "+base64.StdEncoding.EncodeToString([]byte(":"+implementation.PersonalAccessToken))),
			http.WithHeader("Accept", "application/json"),
			http.WithContentType("application/json"),
		},
	}, nil
}

type pipelineRun struct {
	Id     int64     `json:"id"`
	State  string    `json:"state"`
	Result runResult `json:"result"`
	Url    string    `json:"url"`
	Links  struct {
		Web struct {
			Href string `json:"href"`
		} `json:"web"`
	} `json:"_links"`
}

type runResult string

func (run pipelineRun) webUrl() string {
	return cmp.Or(run.Links.Web.Href, run.Url, "N/A")
}

type timelineRecord struct {
	Id         string `json:"id"`
	Name       string `json:"name"`
	Type       string `json:"type"`
	State      string `json:"state"`
	Result     string `json:"result"`
	StartTime  string `json:"startTime"`
	FinishTime string `json:"finishTime"`
	ParentId   string `json:"parentId"`
	Order      int    `json:"order"`
}

type triggerRequest struct {
	TemplateParameters map[string]string `json:"templateParameters"`
	Resources          *resources        `json:"resources,omitzero"`
}

type resources struct {
	Repositories struct {
		Self struct {
			RefName string `json:"refName"`
		} `json:"self"`
	} `json:"repositories"`
}

func (ado azureDevOps) trigger(ctx context.Context, request triggerRequest) (pipelineRun, error) {
	return http.UnmarshalJsonBody[pipelineRun](ado.http.DoRequest(ctx, http.MethodPost, ado.runs, append(ado.options, http.WithJsonBody(request))...))
}

func (ado azureDevOps) run(ctx context.Context, runId int64) (pipelineRun, error) {
	return http.UnmarshalJsonBody[pipelineRun](ado.http.DoRequest(ctx, http.MethodGet, buildRunUrl(ado.runs, runId), ado.options...))
}

func (ado azureDevOps) timeline(ctx context.Context, runId int64) ([]timelineRecord, error) {
	timeline, err := http.UnmarshalJsonBody[struct {
		Records []timelineRecord `json:"records"`
	}](ado.http.DoRequest(ctx, http.MethodGet, buildRunUrl(ado.builds, runId).JoinPath("timeline"), ado.options...))
	if err != nil {
		return nil, err
	}
	return timeline.Records, nil
}

func (ado azureDevOps) cancel(ctx context.Context, runId int64) error {
	return http.IgnoreResponse(ado.http.DoRequest(ctx, http.MethodPatch, buildRunUrl(ado.builds, runId),
		append(ado.options, http.WithJsonBody(map[string]string{"status": "cancelling"}))...))
}

func buildRunUrl(base *url.URL, runId int64) *url.URL {
	return base.JoinPath(strconv.FormatInt(runId, 10)) //nolint:gosec // an integer id needs no escaping
}
