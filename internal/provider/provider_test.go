// SPDX-License-Identifier: MPL-2.0

package provider

import (
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/provider"
	providerschema "github.com/hashicorp/terraform-plugin-framework/provider/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
)

func TestMain(m *testing.M) {
	// Terraform subprocesses and in-process providers must use only fixture credentials.
	for _, key := range []string{"OUTLINE_API_KEY", "OUTLINE_BASE_URL", "OUTLINE_TEAM_ID"} {
		if err := os.Unsetenv(key); err != nil {
			panic(err)
		}
	}
	m.Run()
}

func TestProviderMetadata(t *testing.T) {
	t.Parallel()
	var response provider.MetadataResponse
	New("test")().Metadata(t.Context(), provider.MetadataRequest{}, &response)
	if response.TypeName != "outline" || response.Version != "test" {
		t.Fatalf("unexpected metadata: %v", response)
	}
}

func TestProviderSchema(t *testing.T) {
	t.Parallel()
	var response provider.SchemaResponse
	p := New("test")()
	p.Schema(t.Context(), provider.SchemaRequest{}, &response)
	if response.Diagnostics.HasError() {
		t.Fatal(response.Diagnostics)
	}
	if diags := response.Schema.ValidateImplementation(t.Context()); diags.HasError() {
		t.Fatal(diags)
	}
	if len(response.Schema.Attributes) != 5 || len(response.Schema.Blocks) != 0 {
		t.Fatal("expected five provider attributes and no blocks")
	}
	for _, name := range []string{"base_url", "api_key", "expected_team_id"} {
		attribute, ok := response.Schema.Attributes[name].(providerschema.StringAttribute)
		if !ok || !attribute.Optional || attribute.Required || attribute.Sensitive != (name == "api_key") || attribute.MarkdownDescription == "" {
			t.Fatalf("unexpected %s schema: %v", name, attribute)
		}
	}
	timeout, ok := response.Schema.Attributes["timeout_seconds"].(providerschema.Int64Attribute)
	if !ok || !timeout.Optional || timeout.Required || timeout.Sensitive || len(timeout.Validators) != 1 || timeout.MarkdownDescription == "" {
		t.Fatalf("unexpected timeout_seconds schema: %v", timeout)
	}
	if len(p.Resources(t.Context())) != 6 || len(p.DataSources(t.Context())) != 3 {
		t.Fatal("expected group, user, collection, and group member resources and group/user/collection data sources")
	}
	resources, dataSources := make(map[string]bool), make(map[string]bool)
	for _, constructor := range p.Resources(t.Context()) {
		var metadata resource.MetadataResponse
		constructor().Metadata(t.Context(), resource.MetadataRequest{ProviderTypeName: "outline"}, &metadata)
		resources[metadata.TypeName] = true
	}
	for _, constructor := range p.DataSources(t.Context()) {
		var metadata datasource.MetadataResponse
		constructor().Metadata(t.Context(), datasource.MetadataRequest{ProviderTypeName: "outline"}, &metadata)
		dataSources[metadata.TypeName] = true
	}
	if !resources["outline_group_member"] || dataSources["outline_group_member"] {
		t.Fatal("expected only a group member resource registration")
	}
	for _, name := range []string{"outline_group", "outline_user", "outline_collection"} {
		if !resources[name] || !dataSources[name] {
			t.Fatalf("missing %s registration: resources=%v data sources=%v", name, resources, dataSources)
		}
	}
}

func TestProviderConfigure(t *testing.T) {
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		requests.Add(1)
	}))
	defer server.Close()

	for name, test := range map[string]struct {
		values      map[string]any
		envKey      string
		envURL      string
		wantURL     string
		wantKey     string
		wantTimeout time.Duration
		wantError   string
	}{
		"defaults": {
			envKey: "environment-key", wantURL: defaultBaseURL, wantKey: "environment-key", wantTimeout: 30 * time.Second,
		},
		"environment": {
			envKey: " environment-key ", envURL: server.URL + "/api/",
			wantURL: server.URL + "/api", wantKey: "environment-key", wantTimeout: 30 * time.Second,
		},
		"explicit overrides environment": {
			values: map[string]any{"base_url": " " + server.URL + "/api/ ", "api_key": " configured-key ", "timeout_seconds": 5},
			envKey: "environment-key", envURL: "https://environment.example/api",
			wantURL: server.URL + "/api", wantKey: "configured-key", wantTimeout: 5 * time.Second,
		},
		"unknown base URL does not use environment": {
			values: map[string]any{"base_url": tftypes.UnknownValue}, envURL: server.URL, envKey: "environment-key",
			wantError: "Unknown Outline Base URL",
		},
		"unknown key does not use environment": {
			values: map[string]any{"api_key": tftypes.UnknownValue}, envKey: "environment-key",
			wantError: "Unknown Outline API Key",
		},
		"known team is local only": {
			values: map[string]any{"expected_team_id": groupTestID}, envKey: "environment-key", envURL: server.URL,
			wantURL: server.URL, wantKey: "environment-key", wantTimeout: 30 * time.Second,
		},
		"unknown team": {
			values: map[string]any{"expected_team_id": tftypes.UnknownValue}, envKey: "environment-key",
			wantError: "Unknown Outline Team ID",
		},
		"invalid team": {
			values: map[string]any{"expected_team_id": "fake-secret"}, envKey: "environment-key",
			wantError: "Invalid Outline Team ID",
		},
		"unknown timeout": {
			values: map[string]any{"timeout_seconds": tftypes.UnknownValue}, envKey: "environment-key",
			wantError: "Unknown Outline Timeout",
		},
		"disabled retries":          {values: map[string]any{"rate_limit_wait_seconds": 0}, envKey: "environment-key", wantURL: defaultBaseURL, wantKey: "environment-key", wantTimeout: 30 * time.Second},
		"maximum retry budget":      {values: map[string]any{"rate_limit_wait_seconds": 3600}, envKey: "environment-key", wantURL: defaultBaseURL, wantKey: "environment-key", wantTimeout: 30 * time.Second},
		"unknown rate limit wait":   {values: map[string]any{"rate_limit_wait_seconds": tftypes.UnknownValue}, envKey: "environment-key", wantError: "Unknown Outline Rate Limit Wait"},
		"negative rate limit wait":  {values: map[string]any{"rate_limit_wait_seconds": -1}, envKey: "environment-key", wantError: "rate_limit_wait_seconds must be between"},
		"excessive rate limit wait": {values: map[string]any{"rate_limit_wait_seconds": 3601}, envKey: "environment-key", wantError: "rate_limit_wait_seconds must be between"},
		"missing key":               {wantError: "set api_key or OUTLINE_API_KEY"},
		"blank environment key":     {envKey: " \t ", wantError: "set api_key or OUTLINE_API_KEY"},
		"empty explicit key does not use environment": {
			values: map[string]any{"api_key": ""}, envKey: "environment-key", wantError: "set api_key or OUTLINE_API_KEY",
		},
		"blank explicit key": {
			values: map[string]any{"api_key": " "}, envKey: "environment-key", wantError: "set api_key or OUTLINE_API_KEY",
		},
		"empty explicit URL does not use environment": {
			values: map[string]any{"base_url": ""}, envKey: "environment-key", envURL: server.URL, wantError: "base_url must use HTTP or HTTPS",
		},
		"invalid URL": {
			values: map[string]any{"base_url": "%zz-fake-secret"}, envKey: "environment-key", wantError: "base_url must be a valid",
		},
		"URL credentials": {
			values: map[string]any{"base_url": "https://user:fake-secret@example.com/api"}, envKey: "environment-key",
			wantError: "base_url must not include user credentials",
		},
		"key header injection": {
			values: map[string]any{"api_key": "fake-secret\r\nInjected: header"}, wantError: "api_key must not contain whitespace",
		},
		"zero timeout": {
			values: map[string]any{"timeout_seconds": 0}, envKey: "environment-key", wantError: "timeout_seconds must be between",
		},
		"negative timeout": {
			values: map[string]any{"timeout_seconds": -1}, envKey: "environment-key", wantError: "timeout_seconds must be between",
		},
		"overflowing timeout": {
			values: map[string]any{"timeout_seconds": maxTimeoutSeconds + 1}, envKey: "environment-key", wantError: "timeout_seconds must be between",
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Setenv("OUTLINE_BASE_URL", test.envURL)
			t.Setenv("OUTLINE_API_KEY", test.envKey)
			p := New("test")()
			var response provider.ConfigureResponse
			p.Configure(t.Context(), provider.ConfigureRequest{Config: testProviderConfig(t, p, test.values)}, &response)
			if test.wantError != "" {
				if !response.Diagnostics.HasError() || !strings.Contains(response.Diagnostics[0].Summary()+" "+response.Diagnostics[0].Detail(), test.wantError) {
					t.Fatalf("expected %q, got %v", test.wantError, response.Diagnostics)
				}
				for _, diagnostic := range response.Diagnostics {
					if strings.Contains(diagnostic.Summary()+" "+diagnostic.Detail(), "fake-secret") {
						t.Fatal("configuration diagnostics leaked a secret")
					}
				}
				if response.ResourceData != nil || response.DataSourceData != nil {
					t.Fatal("invalid configuration must not provide a client")
				}
				return
			}
			if response.Diagnostics.HasError() {
				t.Fatal(response.Diagnostics)
			}
			client, ok := response.ResourceData.(*apiClient)
			if !ok || client == nil || response.DataSourceData != client {
				t.Fatal("expected the same non-nil client for resources and data sources")
			}
			if client.baseURL != test.wantURL || client.httpClient.Timeout != test.wantTimeout {
				t.Fatalf("unexpected client URL or timeout: %q, %v", client.baseURL, client.httpClient.Timeout)
			}
			wantBudget := 120 * time.Second
			if configured, ok := test.values["rate_limit_wait_seconds"].(int); ok {
				wantBudget = time.Duration(configured) * time.Second
			}
			if client.rateLimits.budget != wantBudget {
				t.Fatalf("unexpected rate limit wait budget: %s", client.rateLimits.budget)
			}
			transport, ok := client.httpClient.Transport.(*bearerTransport)
			if !ok || transport.apiKey != test.wantKey || transport.userAgent != "terraform-provider-outline/test" {
				t.Fatal("unexpected bearer transport configuration")
			}
		})
	}
	if count := requests.Load(); count != 0 {
		t.Fatalf("Configure made %d API requests", count)
	}
}

func TestProviderConfigureMalformedConfig(t *testing.T) {
	t.Parallel()
	p := New("test")()
	config := testProviderConfig(t, p, nil)
	config.Raw = tftypes.NewValue(tftypes.String, "invalid")
	var response provider.ConfigureResponse
	p.Configure(t.Context(), provider.ConfigureRequest{Config: config}, &response)
	if !response.Diagnostics.HasError() || response.ResourceData != nil || response.DataSourceData != nil {
		t.Fatal("malformed configuration must fail without providing a client")
	}
}

func testProviderConfig(t *testing.T, p provider.Provider, values map[string]any) tfsdk.Config {
	t.Helper()
	var response provider.SchemaResponse
	p.Schema(t.Context(), provider.SchemaRequest{}, &response)
	if response.Diagnostics.HasError() {
		t.Fatal(response.Diagnostics)
	}
	return tfsdk.Config{Schema: response.Schema, Raw: testProviderConfigValue(values)}
}

func testProviderConfigValue(values map[string]any) tftypes.Value {
	attributeTypes := map[string]tftypes.Type{
		"base_url": tftypes.String, "api_key": tftypes.String, "expected_team_id": tftypes.String, "timeout_seconds": tftypes.Number, "rate_limit_wait_seconds": tftypes.Number,
	}
	attributes := make(map[string]tftypes.Value, len(attributeTypes))
	for name, attributeType := range attributeTypes {
		attributes[name] = tftypes.NewValue(attributeType, values[name])
	}
	return tftypes.NewValue(tftypes.Object{AttributeTypes: attributeTypes}, attributes)
}
