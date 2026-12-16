package support

import (
	"encoding/json"
	"strings"
)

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
// plain .05. The klog and logfmt families split their weight across severity
// variants so every level-detection path is exercised. Every message ends
// with the loader/seq identifiers.
func NewPayloadConfigDoc(seed int64) PayloadConfigDoc {
	return PayloadConfigDoc{
		Seed: seed,
		Templates: []PayloadTemplate{
			{Weight: 0.10, Message: `I0920 14:22:00.089385 1 scheduler.go:592] "Successfully bound pod to node"` + idSuffix},
			{Weight: 0.10, Message: `W0920 14:22:00.089385 1 reflector.go:324] watch of *v1.ConfigMap ended with: too old resource version` + idSuffix},
			{Weight: 0.10, Message: `E0920 14:22:00.089385 1 authentication.go:53] Unable to authenticate the request: invalid bearer token` + idSuffix},
			{Weight: 0.10, Message: `F0920 14:22:00.089385 1 pod_workers.go:965] Error syncing pod, skipping invalidation` + idSuffix},
			{Weight: 0.05, Message: `level=warn ts=2026-11-27T10:00:00Z logger=auth.provider msg="connection refused to 10.0.0.5:8080"` + idSuffix},
			{Weight: 0.05, Message: `level=info ts=2026-11-27T10:00:00Z logger=http.client msg="request completed with status 200"` + idSuffix},
			{Weight: 0.05, Message: `level=debug ts=2026-11-27T10:00:00Z logger=pool.manager msg="connection acquired in 12ms"` + idSuffix},
			{Weight: 0.05, Message: `level=error ts=2026-11-27T10:00:00Z logger=queue.dispatch msg="retry exhausted for job 4711"` + idSuffix},
			{Weight: 0.15, Message: `{"level":"info","logger":"http.client","msg":"request completed with status 200"}` + idSuffix},
			{Weight: 0.10, Message: `2026-11-27 10:00:00.123 ERROR com.example.app - processing request took 42ms` + idSuffix},
			{Weight: 0.10, Message: `Apr 24 15:02:47 fedora gnome-session-binary[3056]: GnomeDesktop-WARNING: Could not create transient scope` + idSuffix},
			{Weight: 0.05, Message: `successfully reconciled deployment frontend` + idSuffix},
		},
	}
}

// renderedSuffixBytes estimates the rendered size of idSuffix plus the
// newline the load-client adds: " loader=" + a 1-digit id + " seq=" + a
// 7-digit sequence number + "\n". Sequence numbers start at 0, so early lines
// come out a few bytes shorter.
const renderedSuffixBytes = len(" loader=") + 1 + len(" seq=") + 7 + 1

// padFiller is the padding alphabet. It contains no level keywords (error,
// warn, info, ...), so padding cannot change level detection.
const padFiller = "abcdefghijklmnopqrstuvwxyz0123456789"

// PaddedTo returns a copy of the document whose messages are padded so a
// rendered line, as the load-client writes it, is about lineBytes long. The
// padding is a " pad=<filler>" field inserted before the loader/seq suffix, so
// each message's start (what level detection reads) and the suffix the
// receiver counts stay unchanged. Templates already that long, and a
// lineBytes of 0, are left as they are.
func (d PayloadConfigDoc) PaddedTo(lineBytes int) PayloadConfigDoc {
	out := PayloadConfigDoc{Seed: d.Seed, Templates: make([]PayloadTemplate, len(d.Templates))}
	for i, t := range d.Templates {
		out.Templates[i] = t
		body, ok := strings.CutSuffix(t.Message, idSuffix)
		if !ok {
			continue
		}
		need := lineBytes - len(body) - len(" pad=") - renderedSuffixBytes
		if need <= 0 {
			continue
		}
		pad := strings.Repeat(padFiller, need/len(padFiller)+1)[:need]
		out.Templates[i].Message = body + " pad=" + pad + idSuffix
	}
	return out
}

// JSON encodes the document for the payload ConfigMap.
func (d PayloadConfigDoc) JSON() ([]byte, error) { return json.Marshal(d) }
