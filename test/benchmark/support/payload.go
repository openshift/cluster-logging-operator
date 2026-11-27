package support

import "encoding/json"

const (
	// SeqPlaceholder is replaced by the load-client with a per-process
	// monotonic counter starting at 0.
	SeqPlaceholder = "{{SEQ}}"
	// LoaderIDPlaceholder is replaced by the load-client with --loader-id.
	LoaderIDPlaceholder = "{{LOADER_ID}}"

	// idSuffix is appended to every message so the counting grep
	// (loader=[0-9]* seq=[0-9]*) can find each record.
	idSuffix = " loader=" + LoaderIDPlaceholder + " seq=" + SeqPlaceholder
)

// PayloadTemplate is one weighted message template of the load-client payload config.
type PayloadTemplate struct {
	Weight  float64 `json:"weight"`
	Message string  `json:"message"`
}

// PayloadConfigDoc is the JSON document consumed by the load-client's
// --payload-config flag.
type PayloadConfigDoc struct {
	Seed      int64             `json:"seed"`
	Templates []PayloadTemplate `json:"templates"`
}

// NewPayloadConfigDoc returns the level-mix payload config: six log-format
// families weighted klog .40, logfmt .20, json .15, timestamp .10, keyword .10,
// plain .05. Every message ends with the loader/seq identifiers.
func NewPayloadConfigDoc(seed int64) PayloadConfigDoc {
	return PayloadConfigDoc{
		Seed: seed,
		Templates: []PayloadTemplate{
			{Weight: 0.40, Message: `I0920 14:22:00.089385 1 scheduler.go:592] "Successfully bound pod to node"` + idSuffix},
			{Weight: 0.20, Message: `level=warn ts=2026-11-27T10:00:00Z logger=auth.provider msg="connection refused to 10.0.0.5:8080"` + idSuffix},
			{Weight: 0.15, Message: `{"level":"info","logger":"http.client","msg":"request completed with status 200"}` + idSuffix},
			{Weight: 0.10, Message: `2026-11-27 10:00:00.123 ERROR com.example.app - processing request took 42ms` + idSuffix},
			{Weight: 0.10, Message: `Apr 24 15:02:47 fedora gnome-session-binary[3056]: GnomeDesktop-WARNING: Could not create transient scope` + idSuffix},
			{Weight: 0.05, Message: `successfully reconciled deployment frontend` + idSuffix},
		},
	}
}

// JSON encodes the document for the payload ConfigMap.
func (d PayloadConfigDoc) JSON() ([]byte, error) { return json.Marshal(d) }
