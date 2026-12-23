package vector

import (
	"fmt"
	"github.com/openshift/cluster-logging-operator/internal/utils"
	"regexp"
	"strings"

	"github.com/openshift/cluster-logging-operator/internal/collector/vector"

	log "github.com/ViaQ/logerr/v2/log/static"
	"github.com/openshift/cluster-logging-operator/internal/constants"
	"github.com/openshift/cluster-logging-operator/internal/runtime"
	"github.com/openshift/cluster-logging-operator/test/client"
	"github.com/openshift/cluster-logging-operator/test/framework/functional/common"
)

type VectorCollector struct {
	*client.Test
}

func (c *VectorCollector) String() string {
	return constants.VectorName
}

func (c *VectorCollector) DeployConfigMapForConfig(name, config, clfName, clfYaml string) error {
	log.V(2).Info("Creating config configmap")
	configmap := runtime.NewConfigMap(c.NS.Name, name, map[string]string{})
	runtime.NewConfigMapBuilder(configmap).
		Add(vector.ConfigFile, config).
		Add("clfyaml", clfYaml).
		Add("run.sh", fmt.Sprintf(vector.RunVectorScript, vector.GetDataPath(c.NS.Name, clfName)))
	if err := c.Create(configmap); err != nil {
		return err
	}
	return nil
}

func (c *VectorCollector) BuildCollectorContainer(b *runtime.ContainerBuilder, nodeName string) *runtime.ContainerBuilder {
	return b.AddEnvVar("VECTOR_LOG", common.AdaptLogLevel()).
		AddEnvVar("VECTOR_RAISE_FD_LIMIT", "true").
		AddEnvVarFromFieldRef("POD_IP", "status.podIP").
		AddEnvVar("NODE_NAME", nodeName).
		AddEnvVar("VECTOR_INTERNAL_LOG_RATE_LIMIT", "0").
		AddEnvVarFromFieldRef("VECTOR_SELF_NODE_NAME", "spec.nodeName").
		AddVolumeMount("config", "/etc/vector", "", true).
		AddVolumeMount("entrypoint", "/opt/app-root/src/run.sh", "run.sh", true).
		AddVolumeMount("certs", "/etc/collector/metrics", "", true).
		WithCmd([]string{"/opt/app-root/src/run.sh"})
}

func (c *VectorCollector) IsStarted(logs string) bool {
	return strings.Contains(logs, "Vector has started.")
}

func (c *VectorCollector) Image() string {
	return utils.GetComponentImage(constants.VectorName)
}

// fakeJournalSource replaces the journald source with a file source reading
// the fake journal written by the test framework. It must stay in the same
// YAML shape (2-space indent, sorted keys) as the generated collector config.
const fakeJournalSource = `  fake_input_infrastructure_journal:
    glob_minimum_cooldown_ms: 15000
    host_key: hostname
    include:
    - /var/log/fakejournal/0.log
    type: file
`

// fakeJournalTransforms parse the fake journal entries. The second transform
// keeps the name of the removed journald source so the downstream
// input_infrastructure_journal_meta transform keeps its wiring.
const fakeJournalTransforms = `  parse_journal_message:
    inputs:
    - fake_input_infrastructure_journal
    source: |-
      content = parse_json!(.message)
      .parsed = content
    type: remap
  input_infrastructure_journal:
    inputs:
    - parse_journal_message
    source: |-
      if exists(.parsed) {
        for_each(object!(.parsed)) -> |key,value| {
          . = set!(.,[key],value)
        }
        del(.parsed)
      }
      if exists(.MESSAGE) {
        .message = del(.MESSAGE)
      }
    type: remap
`

// The section keys must be matched as complete unindented lines: a component
// named e.g. "app-sources" renders a key ending in "sources:" (inside the
// alphabetically earlier sinks/sources sections) that would otherwise receive
// the insertion and corrupt the config.
var (
	journalSourceSection    = regexp.MustCompile(`(?m)^sources:\n`)
	journalTransformSection = regexp.MustCompile(`(?m)^transforms:\n`)
)

func (c *VectorCollector) ModifyConfig(conf string) string {
	//remove journal for now since we can not mimic it: swap the journald source
	//for a file source reading the fake journal, and rewire the journal pipeline
	re := regexp.MustCompile(`(?m)^  input_infrastructure_journal:\n(?:    .*\n?)*`)
	if !re.MatchString(conf) {
		return conf
	}
	conf = string(re.ReplaceAll([]byte(conf), []byte("")))
	conf = string(journalSourceSection.ReplaceAll([]byte(conf), []byte("sources:\n"+fakeJournalSource)))
	conf = string(journalTransformSection.ReplaceAll([]byte(conf), []byte("transforms:\n"+fakeJournalTransforms)))
	return conf
}
