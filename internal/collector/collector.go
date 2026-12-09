package collector

import (
	"fmt"
	"strings"

	"k8s.io/apimachinery/pkg/util/intstr"

	log "github.com/ViaQ/logerr/v2/log/static"
	"github.com/openshift/cluster-logging-operator/internal/auth"
	"github.com/openshift/cluster-logging-operator/internal/collector/common"
	"github.com/openshift/cluster-logging-operator/internal/runtime"

	configv1 "github.com/openshift/api/config/v1"
	obs "github.com/openshift/cluster-logging-operator/api/observability/v1"
	internalobs "github.com/openshift/cluster-logging-operator/internal/api/observability"
	"github.com/openshift/cluster-logging-operator/internal/collector/otelc"
	"github.com/openshift/cluster-logging-operator/internal/collector/vector"
	"github.com/openshift/cluster-logging-operator/internal/constants"
	"github.com/openshift/cluster-logging-operator/internal/factory"
	"github.com/openshift/cluster-logging-operator/internal/utils"
	apps "k8s.io/api/apps/v1"
	v1 "k8s.io/api/core/v1"
)

const (
	//DefaultMaxUnavailable is the maxUnavailable collector setting when not defined by spec.collector.maxUnavailable
	DefaultMaxUnavailable = "100%"

	defaultAudience                            = "openshift"
	clusterLoggingPriorityClassName            = "system-node-critical"
	saTokenVolumeName                          = "sa-token"
	saTokenExpirationSecs                      = 3600 //1 hour
	defaultTerminationGracePeriodSeconds int64 = 10
	tmpVolumeName                              = "tmp"
	tmpPath                                    = "/tmp"
)

type Visitor func(collector *v1.Container, podSpec *v1.PodSpec, resNames *factory.ForwarderResourceNames, namespace, logLevel string)

// ContainerVisitor modifies the collector container with implementation
// specific changes; it runs before NewCollectorContainer returns
type ContainerVisitor func(collector *v1.Container)
type CommonLabelVisitor func(o runtime.Object)
type PodLabelVisitor func(o runtime.Object)

type Factory struct {
	ConfigHash             string
	CollectorSpec          obs.CollectorSpec
	ClusterID              string
	ImageName              string
	Visit                  Visitor
	VisitContainer         ContainerVisitor
	Secrets                internalobs.Secrets
	ConfigMaps             internalobs.ConfigMaps
	ForwarderSpec          obs.ClusterLogForwarderSpec
	CommonLabelInitializer CommonLabelVisitor
	PodLabelVisitor        PodLabelVisitor
	ResourceNames          *factory.ForwarderResourceNames
	isDaemonset            bool
	annotations            map[string]string
}

// CollectorResourceRequirements returns the resource requirements for a given collector implementation
// or it's default if none are specified
func (f *Factory) CollectorResourceRequirements() v1.ResourceRequirements {
	if f.CollectorSpec.Resources == nil {
		return v1.ResourceRequirements{}
	}
	return *f.CollectorSpec.Resources
}

func (f *Factory) NodeSelector() map[string]string {
	return f.CollectorSpec.NodeSelector
}
func (f *Factory) Tolerations() []v1.Toleration {
	return f.CollectorSpec.Tolerations
}
func (f *Factory) Affinity() *v1.Affinity {
	return f.CollectorSpec.Affinity
}

// ConfigMapHash returns the content hash of the output configmaps the
// collector mounts
func (f *Factory) ConfigMapHash() string {
	return f.ConfigMaps.Hash64a()
}

func (f *Factory) MaxUnavailable() intstr.IntOrString {
	if f.CollectorSpec.MaxUnavailable != nil {
		return *f.CollectorSpec.MaxUnavailable
	}
	if f.annotations != nil {
		if value, found := f.annotations[constants.AnnotationMaxUnavailable]; found {
			return intstr.Parse(value)
		}
	}
	return intstr.Parse(DefaultMaxUnavailable)
}

func New(confHash, clusterID string, collectorSpec *obs.CollectorSpec, secrets internalobs.Secrets, configMaps internalobs.ConfigMaps, forwarderSpec obs.ClusterLogForwarderSpec, resNames *factory.ForwarderResourceNames, isDaemonset bool, annotations map[string]string) *Factory {
	if collectorSpec == nil {
		collectorSpec = &obs.CollectorSpec{}
	}
	factory := &Factory{
		ClusterID:     clusterID,
		ConfigHash:    confHash,
		CollectorSpec: *collectorSpec,
		ConfigMaps:    configMaps,
		Secrets:       secrets,
		ForwarderSpec: forwarderSpec,
		ResourceNames: resNames,
		isDaemonset:   isDaemonset,
		annotations:   annotations,
	}
	// the collector type selects the implementation the factory deploys:
	// the image, the visitors customizing the collector container with the
	// implementation specific changes, and the pod label excluding the
	// collector's own logs from collection
	switch collectorSpec.Type {
	case obs.CollectorTypeOtel:
		factory.ImageName = constants.ComponentNameOtelc
		factory.Visit = otelc.CollectorVisitor
		factory.VisitContainer = otelc.ContainerVisitor
		factory.PodLabelVisitor = otelc.PodLogExcludeLabel
	default:
		factory.ImageName = constants.VectorName
		factory.Visit = vector.CollectorVisitor
		factory.VisitContainer = vector.ContainerVisitor
		factory.PodLabelVisitor = vector.PodLogExcludeLabel
	}
	factory.CommonLabelInitializer = func(o runtime.Object) {
		runtime.SetCommonLabels(o, factory.ImageName, resNames.ForwarderName, constants.CollectorName)
	}
	return factory
}

func (f *Factory) NewDaemonSet(namespace, name string, trustedCABundle *v1.ConfigMap, tlsProfileSpec configv1.TLSProfileSpec) *apps.DaemonSet {
	podSpec := f.NewPodSpec(trustedCABundle, f.ForwarderSpec, f.ClusterID, tlsProfileSpec, namespace)
	ds := factory.NewDaemonSet(namespace, name, name, constants.CollectorName, f.ImageName, f.MaxUnavailable(), *podSpec, f.CommonLabelInitializer, f.PodLabelVisitor)
	ds.Spec.Template.Annotations[constants.AnnotationSecretHash] = f.Secrets.Hash64a()
	ds.Spec.Template.Annotations[constants.AnnotationConfigMapHash] = f.ConfigMaps.Hash64a()
	return ds
}

func (f *Factory) NewDeployment(namespace, name string, trustedCABundle *v1.ConfigMap, tlsProfileSpec configv1.TLSProfileSpec) *apps.Deployment {
	podSpec := f.NewPodSpec(trustedCABundle, f.ForwarderSpec, f.ClusterID, tlsProfileSpec, namespace)
	dpl := factory.NewDeployment(namespace, name, constants.CollectorName, f.ImageName, 2, *podSpec, f.CommonLabelInitializer, f.PodLabelVisitor)
	dpl.Spec.Template.Annotations[constants.AnnotationSecretHash] = f.Secrets.Hash64a()
	dpl.Spec.Template.Annotations[constants.AnnotationConfigMapHash] = f.ConfigMaps.Hash64a()
	return dpl
}

func (f *Factory) NewPodSpec(trustedCABundle *v1.ConfigMap, spec obs.ClusterLogForwarderSpec, clusterID string, tlsProfileSpec configv1.TLSProfileSpec, namespace string) *v1.PodSpec {

	var gracePeriod *int64
	if f.CollectorSpec.TerminationGracePeriodSeconds != nil {
		gracePeriod = f.CollectorSpec.TerminationGracePeriodSeconds
	} else {
		gracePeriod = utils.GetPtr(defaultTerminationGracePeriodSeconds)
	}

	podSpec := &v1.PodSpec{
		NodeSelector:                  utils.EnsureLinuxNodeSelector(f.NodeSelector()),
		PriorityClassName:             clusterLoggingPriorityClassName,
		ServiceAccountName:            f.ResourceNames.ServiceAccount,
		TerminationGracePeriodSeconds: gracePeriod,
		Tolerations:                   append(constants.DefaultTolerations(), f.Tolerations()...),
		Affinity:                      f.Affinity(),

		Volumes: []v1.Volume{
			{Name: tmpVolumeName, VolumeSource: v1.VolumeSource{EmptyDir: &v1.EmptyDirVolumeSource{Medium: v1.StorageMediumMemory}}},
		},
	}

	if f.isDaemonset {
		for _, source := range common.LogSourceVolumes(spec.Inputs) {
			podSpec.Volumes = append(podSpec.Volumes,
				v1.Volume{Name: source.Name, VolumeSource: v1.VolumeSource{HostPath: &v1.HostPathVolumeSource{Path: source.Path}}},
			)
		}
	}

	secretVolumes := AddSecretVolumes(podSpec, f.Secrets)
	configmapVolumes := AddConfigmapVolumes(podSpec, f.ConfigMaps)
	if internalobs.Outputs(spec.Outputs).NeedServiceAccountToken() {
		AddServiceAccountProjectedVolume(podSpec, defaultAudience)
	}

	collector := f.NewCollectorContainer(spec.Inputs, spec.Outputs, secretVolumes, configmapVolumes, clusterID)

	addTrustedCABundle(collector, podSpec, trustedCABundle)

	f.Visit(collector, podSpec, f.ResourceNames, namespace, LogLevel(f.annotations))

	podSpec.Containers = []v1.Container{
		*collector,
	}
	return podSpec
}

// NewCollectorContainer is a constructor for creating the collector container spec.  Note the secretNames are assumed
// to be a unique list
func (f *Factory) NewCollectorContainer(inputs internalobs.Inputs, outputs internalobs.Outputs, secretVolumes, configmapVolumes []string, clusterID string) *v1.Container {
	collector := runtime.NewContainer(constants.CollectorName, utils.GetComponentImage(f.ImageName), v1.PullIfNotPresent, f.CollectorSpec.Resources)
	collector.TerminationMessagePolicy = v1.TerminationMessageFallbackToLogsOnError
	// the env vars common to every collector implementation; the ports,
	// implementation specific env vars, and volume mounts beyond the common
	// ones are added by the container visitor
	collector.Env = []v1.EnvVar{
		{Name: "COLLECTOR_CONF_HASH", Value: f.ConfigHash},
		{Name: "OPENSHIFT_CLUSTER_ID", Value: clusterID},
	}
	collector.Env = append(collector.Env, utils.GetProxyEnvVars()...)

	collector.VolumeMounts = []v1.VolumeMount{
		{Name: tmpVolumeName, MountPath: tmpPath},
	}

	if f.isDaemonset {
		for _, source := range common.LogSourceVolumes(inputs) {
			collector.VolumeMounts = append(collector.VolumeMounts, v1.VolumeMount{Name: source.Name, ReadOnly: true, MountPath: source.Path})
		}
		AddSecurityContextTo(collector)
	}

	AddVolumeMounts(collector, secretVolumes, common.SecretBasePath)
	AddVolumeMounts(collector, configmapVolumes, func(name string) string {
		return common.ConfigMapBasePath(strings.TrimPrefix(name, "config-"))
	})

	if outputs.NeedServiceAccountToken() {
		AddVolumeMounts(collector, []string{saTokenVolumeName}, func(name string) string {
			// projected sa tokens are created in their own 'token' directory at this path
			return constants.ServiceAccountSecretPath
		})
	}

	// apply the implementation specific changes before returning
	if f.VisitContainer != nil {
		f.VisitContainer(collector)
	}

	return collector
}

func sanitizeVolumeName(input string) string {
	return strings.ReplaceAll(input, ".", "")
}

// AddVolumeMounts to the collector container
func AddVolumeMounts(collector *v1.Container, names []string, path func(string) string) {
	log.WithName("AddVolumeMounts").V(4).Info("volumeMounts", "names", names)
	for _, name := range names {
		log.WithName("volumeMount").V(4).Info("mount", "name", name)
		collector.VolumeMounts = append(collector.VolumeMounts, v1.VolumeMount{
			Name:      sanitizeVolumeName(name),
			ReadOnly:  true,
			MountPath: path(name),
		})
	}
}

// AddSecretVolumes adds secret volumes to the pod spec for the unique set of output secrets and returns the list of
// the names
func AddSecretVolumes(podSpec *v1.PodSpec, secrets internalobs.Secrets) []string {
	names := secrets.Names()
	log.WithName("AddSecretVolumes").V(4).Info("volumes", "names", secrets.Names())
	for _, name := range names {
		log.WithName("AddSecretVolumes").V(4).Info("secret", "name", name)
		podSpec.Volumes = append(podSpec.Volumes, v1.Volume{
			Name: sanitizeVolumeName(name),
			VolumeSource: v1.VolumeSource{
				Secret: &v1.SecretVolumeSource{
					SecretName: name,
				},
			},
		})
	}
	return names
}

// AddConfigmapVolumes adds configmap volumes to the pod spec for the unique set of configmaps and returns the list of
// the named volumes where the names are of the format 'config-<ConfigMap.Name>'
func AddConfigmapVolumes(podSpec *v1.PodSpec, configMaps internalobs.ConfigMaps) (results []string) {
	names := configMaps.Names()
	log.WithName("AddConfigmapVolumes").V(4).Info("volumes", "names", names)
	for _, name := range names {
		vName := fmt.Sprintf("config-%s", name)
		log.WithName("AddConfigmapVolumes").V(4).Info("configmap", "name", vName)
		results = append(results, vName)
		podSpec.Volumes = append(podSpec.Volumes, v1.Volume{
			Name: sanitizeVolumeName(vName),
			VolumeSource: v1.VolumeSource{
				ConfigMap: &v1.ConfigMapVolumeSource{
					LocalObjectReference: v1.LocalObjectReference{
						Name: name,
					},
				},
			},
		})
	}
	return results
}

// AddServiceAccountProjectedVolume adds ServiceAccountTokenProjection to the podspec and returns the named sa volume
func AddServiceAccountProjectedVolume(podSpec *v1.PodSpec, audience string) {
	podSpec.Volumes = append(podSpec.Volumes,
		v1.Volume{
			Name: saTokenVolumeName,
			VolumeSource: v1.VolumeSource{
				Projected: &v1.ProjectedVolumeSource{
					Sources: []v1.VolumeProjection{
						{
							ServiceAccountToken: &v1.ServiceAccountTokenProjection{
								Audience:          audience,
								ExpirationSeconds: utils.GetPtr[int64](saTokenExpirationSecs),
								Path:              constants.TokenKey,
							},
						},
					},
				},
			},
		})
}

func AddSecurityContextTo(container *v1.Container) *v1.Container {
	container.SecurityContext = &v1.SecurityContext{
		Capabilities: &v1.Capabilities{
			Drop: auth.RequiredDropCapabilities,
		},
		SELinuxOptions: &v1.SELinuxOptions{
			Type: "spc_t",
		},
		ReadOnlyRootFilesystem:   utils.GetPtr(true),
		AllowPrivilegeEscalation: utils.GetPtr(false),
		SeccompProfile: &v1.SeccompProfile{
			Type: v1.SeccompProfileTypeRuntimeDefault,
		},
	}
	return container
}

func addTrustedCABundle(collector *v1.Container, podSpec *v1.PodSpec, trustedCABundleCM *v1.ConfigMap) {
	if trustedCABundleCM != nil {
		if bundle, found := hasTrustedCABundle(trustedCABundleCM); found {
			collector.VolumeMounts = append(collector.VolumeMounts,
				v1.VolumeMount{
					Name:      constants.VolumeNameTrustedCA,
					ReadOnly:  true,
					MountPath: constants.TrustedCABundleMountDir,
				})

			podSpec.Volumes = append(podSpec.Volumes,
				v1.Volume{
					Name: constants.VolumeNameTrustedCA,
					VolumeSource: v1.VolumeSource{
						ConfigMap: &v1.ConfigMapVolumeSource{
							LocalObjectReference: v1.LocalObjectReference{
								Name: trustedCABundleCM.Name,
							},
							Items: []v1.KeyToPath{
								{
									Key:  constants.TrustedCABundleKey,
									Path: constants.TrustedCABundleMountFile,
								},
							},
						},
					},
				})
			if bundleHash, err := utils.CalculateMD5Hash(bundle); err == nil {
				collector.Env = append(collector.Env, v1.EnvVar{
					Name:  common.TrustedCABundleHashName,
					Value: bundleHash,
				})
			} else {
				log.V(0).Error(err, "There was an error trying to calculate the hash of the trusted CA", "bundle")
			}
		}
	}
}

func hasTrustedCABundle(configMap *v1.ConfigMap) (string, bool) {
	if configMap == nil {
		return "", false
	}
	caBundle, ok := configMap.Data[constants.TrustedCABundleKey]
	return caBundle, ok && caBundle != ""
}

func LogLevel(annotations map[string]string) string {
	if level, ok := annotations[constants.AnnotationVectorLogLevel]; ok {
		return level
	}
	return "warn"
}
