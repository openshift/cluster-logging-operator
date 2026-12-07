package inputs

import (
	"fmt"

	"github.com/openshift/cluster-logging-operator/internal/constants"
	"k8s.io/apimachinery/pkg/api/resource"
)

// validateMaxMessageSize rejects a configured MaxMessageSize that exceeds the maximum allowed limit.
func validateMaxMessageSize(maxMessageSize *resource.Quantity) (results []string) {
	if maxMessageSize == nil {
		return results
	}
	if size := maxMessageSize.Value(); size > constants.MaxMessageSizeLimit {
		results = append(results, fmt.Sprintf("tuning.maxMessageSize must not exceed %d bytes, got %d bytes", constants.MaxMessageSizeLimit, size))
	}
	return results
}
