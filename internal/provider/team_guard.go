// SPDX-License-Identifier: MPL-2.0

package provider

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"sync"

	"github.com/glitchedmob/terraform-provider-outline/internal/client"
	"github.com/google/uuid"
)

var errTeamMismatch = errors.New("auth.info returned a workspace that does not match expected_team_id; check base_url and the API key")
var errTeamUnverified = errors.New("could not verify expected_team_id with auth.info; check the Outline URL, API key, and access to auth.info")

type teamGuard struct {
	next     client.HttpRequestDoer
	auth     *http.Request
	expected uuid.UUID
	verified sync.Map
}

func (g *teamGuard) Do(req *http.Request) (*http.Response, error) {
	ctx := req.Context()
	// Terraform cancels each RPC context on return. Share only the team check
	// within that RPC, never an admin decision or a previous RPC's identity.
	done := ctx.Done()
	explicit := req.Method == g.auth.Method && req.URL.String() == g.auth.URL.String()
	if _, ok := g.verified.Load(done); ok && !explicit {
		return g.next.Do(req)
	}
	auth := req
	if !explicit {
		auth = g.auth.Clone(ctx)
	}
	response, err := g.verify(auth)
	if err != nil {
		g.verified.Delete(done)
		if !explicit && req.Body != nil {
			_ = req.Body.Close()
		}
		return nil, err
	}
	if done != nil {
		if _, loaded := g.verified.LoadOrStore(done, struct{}{}); !loaded {
			context.AfterFunc(ctx, func() { g.verified.Delete(done) })
		}
	}
	if explicit {
		response.HTTPResponse.Body = io.NopCloser(bytes.NewReader(response.Body))
		return response.HTTPResponse, nil
	}
	return g.next.Do(req)
}

func (g *teamGuard) verify(req *http.Request) (*client.AuthInfoResponse, error) {
	raw, err := g.next.Do(req)
	if err != nil {
		return nil, errTeamUnverified
	}
	response, err := client.ParseAuthInfoResponse(raw)
	if err != nil || !jsonContentType(raw.Header.Values("Content-Type")) || response.JSON200 == nil {
		return nil, errTeamUnverified
	}
	body := response.JSON200
	if checkEnvelope("auth.info", body.Ok, body.Status) != nil || body.Data == nil || body.Data.Team == nil || body.Data.Team.Id == nil || *body.Data.Team.Id == uuid.Nil {
		return nil, errTeamUnverified
	}
	if *body.Data.Team.Id != g.expected {
		return nil, errTeamMismatch
	}
	return response, nil
}
