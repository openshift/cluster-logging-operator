// Package auth maps the ClusterLogForwarder authentication specs onto the
// otelc authenticator extensions
package auth

import (
	obs "github.com/openshift/cluster-logging-operator/api/observability/v1"
	internalobs "github.com/openshift/cluster-logging-operator/internal/api/observability"
	"github.com/openshift/cluster-logging-operator/internal/constants"
	"github.com/openshift/cluster-logging-operator/internal/generator/framework"
	"github.com/openshift/cluster-logging-operator/internal/generator/impl/otelc/api/extensions"
	"github.com/openshift/cluster-logging-operator/internal/utils"
)

// NewBearerTokenAuthExtension returns the bearertokenauth extension reading
// the token from wherever the bearer token spec designates: the projected
// service account token secret, or a user supplied secret. It returns nil
// when the spec does not resolve to a token source
func NewBearerTokenAuthExtension(outputID string, token *obs.BearerToken, op utils.Options) *extensions.BearerTokenAuth {
	switch token.From {
	case obs.BearerTokenFromServiceAccount:
		if name, found := utils.GetOption[string](op, framework.OptionServiceAccountTokenSecretName, ""); found {
			tokenPath := internalobs.SecretPath(name, constants.TokenKey, "%s")
			return extensions.NewBearerTokenAuth(outputID, tokenPath)
		}
	case obs.BearerTokenFromSecret:
		if token.Secret != nil {
			tokenPath := internalobs.SecretPath(token.Secret.Name, token.Secret.Key, "%s")
			return extensions.NewBearerTokenAuth(outputID, tokenPath)
		}
	}
	return nil
}
