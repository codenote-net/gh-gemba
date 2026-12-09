package cmd

import (
	"context"
	"errors"
	"fmt"
	"io"

	"github.com/codenote-net/gh-gemba/internal/activity"
	"github.com/codenote-net/gh-gemba/internal/activity/collect"
	"github.com/codenote-net/gh-gemba/internal/ghclient"
	"github.com/codenote-net/gh-gemba/internal/store"
)

const enterpriseHint = "Use an enterprise owner credential with read:enterprise, or specify an accessible --org or --repo. For GitHub CLI OAuth, run gh auth refresh -s read:enterprise."

func resolveEnterprise(ctx context.Context, params activity.Params, checkpoints *store.Store,
	open func() (*ghclient.Client, error), stderr io.Writer) (*activity.EnterpriseExpansion, *activity.SkippedSource, error) {
	state, err := checkpoints.Enterprise()
	if err != nil || state != nil {
		return state, nil, err
	}
	if ctx.Err() != nil {
		return nil, nil, incompleteRun{ctx.Err()}
	}
	client, err := open()
	if err != nil {
		return nil, nil, err
	}
	before := client.Stats().PartialSSO
	orgs, err := collect.ExpandEnterprise(ctx, client, params.Enterprise)
	if ctx.Err() != nil {
		return nil, nil, incompleteRun{ctx.Err()}
	}
	if err != nil {
		hint := ssoHint(err, enterpriseHint)
		if len(params.Orgs) == 0 && len(params.Repos) == 0 {
			return nil, nil, fmt.Errorf("expand enterprise: %w. Specify --org to continue. %s", err, hint)
		}
		skipped := activity.SkippedSource{Source: "enterprise expansion: " + params.Enterprise, Reason: err.Error(), Hint: hint}
		_, _ = fmt.Fprintf(stderr, "Warning: %s skipped: %s. %s\n", skipped.Source, skipped.Reason, skipped.Hint)
		// Preserve the cause for the exit verdict after fallback collection.
		return nil, &skipped, err
	}
	state = &activity.EnterpriseExpansion{Organizations: orgs, PartialSSO: client.Stats().PartialSSO > before}
	if err := checkpoints.SaveEnterprise(*state); err != nil {
		return nil, nil, err
	}
	return state, nil, nil
}

func ssoHint(err error, fallback string) string {
	var skip *ghclient.SkipError
	if errors.As(err, &skip) && skip.RequiresSSO {
		if skip.AuthorizationURL != "" {
			return appendHint("Authorize GitHub SSO: "+skip.AuthorizationURL, fallback)
		}
		return appendHint("Authorize the GitHub CLI credential for the affected organization.", fallback)
	}
	return fallback
}

func appendHint(sso, fallback string) string {
	if fallback == "" {
		return sso
	}
	return sso + " " + fallback
}
