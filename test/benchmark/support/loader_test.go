package support

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/openshift/cluster-logging-operator/internal/runtime"
	corev1 "k8s.io/api/core/v1"
)

var _ = Describe("PollSentCount", func() {
	It("retries through missing and empty reads until a count appears", func() {
		calls := 0
		read := func() (string, error) {
			calls++
			switch calls {
			case 1:
				return "", errors.New("No such file or directory")
			case 2:
				return "", nil // file created but not yet written
			default:
				return "4400\n", nil
			}
		}
		n, err := PollSentCount(read, time.Millisecond, time.Second)
		Expect(err).ToNot(HaveOccurred())
		Expect(n).To(Equal(4400))
		Expect(calls).To(Equal(3))
	})

	It("times out carrying the last read error", func() {
		_, err := PollSentCount(func() (string, error) { return "", errors.New("missing") }, time.Millisecond, 20*time.Millisecond)
		Expect(err).To(HaveOccurred())
		Expect(err.Error()).To(ContainSubstring("missing"))
	})
})

var _ = Describe("DivideRate", func() {
	DescribeTable("splits the total across loaders",
		func(total, n int, want []int) {
			Expect(DivideRate(total, n)).To(Equal(want))
		},
		Entry("even split", 6000, 4, []int{1500, 1500, 1500, 1500}),
		Entry("remainder goes to the first loader", 6001, 4, []int{1501, 1500, 1500, 1500}),
		Entry("single loader", 10, 1, []int{10}),
	)
})

var _ = Describe("ParseCount", func() {
	It("parses a trimmed integer", func() {
		n, err := ParseCount("123\n")
		Expect(err).ToNot(HaveOccurred())
		Expect(n).To(Equal(123))
	})

	It("parses zero", func() {
		n, err := ParseCount("0")
		Expect(err).ToNot(HaveOccurred())
		Expect(n).To(BeZero())
	})

	It("rejects non-numeric input", func() {
		_, err := ParseCount("abc")
		Expect(err).To(HaveOccurred())
	})

	It("counts zero for empty and missing files and unique pairs for duplicates", func() {
		dir := tempDir()
		empty := filepath.Join(dir, "empty.log")
		Expect(os.WriteFile(empty, nil, 0644)).To(Succeed())
		for _, p := range []string{filepath.Join(dir, "missing.log"), empty} {
			out, err := exec.Command("sh", "-c", CountCommand(p)).Output()
			Expect(err).ToNot(HaveOccurred(), p)
			n, err := ParseCount(string(out))
			Expect(err).ToNot(HaveOccurred(), p)
			Expect(n).To(BeZero(), p)
		}
		// duplicates and extra text collapse to unique pairs
		f := filepath.Join(dir, "dups.log")
		_ = os.WriteFile(f, []byte("x loader=0 seq=1\nx loader=0 seq=1\ny loader=1 seq=1\n"), 0644)
		out, _ := exec.Command("sh", "-c", CountCommand(f)).Output()
		n, _ := ParseCount(string(out))
		Expect(n).To(Equal(2), "expected 2 unique pairs")
	})
})

var _ = Describe("NewPayloadConfigMap", func() {
	It("stores the payload JSON under payload.json", func() {
		cm := NewPayloadConfigMap("ns", "loader-payload", []byte(`{"seed":1}`))
		Expect(cm.Namespace).To(Equal("ns"))
		Expect(cm.Name).To(Equal("loader-payload"))
		Expect(cm.Data).To(Equal(map[string]string{"payload.json": `{"seed":1}`}))
	})
})

var _ = Describe("LoaderVisitor", func() {
	const image = "example.com/load-client:test"

	volume := func(pod *corev1.Pod, name string) *corev1.Volume {
		for i := range pod.Spec.Volumes {
			if pod.Spec.Volumes[i].Name == name {
				return &pod.Spec.Volumes[i]
			}
		}
		return nil
	}

	It("adds the payload volume and a configured load-client container", func() {
		pod := &corev1.Pod{}
		b := runtime.NewPodBuilder(pod)
		v := LoaderVisitor(image, "cm", LoaderSpec{Name: "loader-0", RatePerSecond: 1000, Duration: 2 * time.Minute})
		Expect(v(b)).To(Succeed())
		vol := volume(pod, "loader-payload")
		Expect(vol).ToNot(BeNil(), "missing configmap volume: %+v", pod.Spec.Volumes)
		Expect(vol.ConfigMap).ToNot(BeNil())
		Expect(vol.ConfigMap.Name).To(Equal("cm"))
		Expect(pod.Spec.Containers).To(HaveLen(1))
		c := pod.Spec.Containers[0]
		Expect(c.Name).To(Equal("loader-0"))
		Expect(c.Image).To(Equal(image))
		Expect(c.Command).To(BeEmpty())
		Expect(c.Env).To(BeEmpty())
		Expect(c.Args).To(Equal([]string{
			"--command=generate",
			"--destination=stdout",
			"--log-format=raw",
			"--log-type=config",
			"--payload-config=/tmp/loader/payload.json",
			"--logs-per-second=1000",
			"--loader-id=0",
			"--start-signal-file=/tmp/loader-start/start",
			"--duration=120s",
			"--sent-count-file=/tmp/sent-0",
			"--web-listen-address=",
		}))
		Expect(c.VolumeMounts).To(HaveLen(2))
		Expect(c.VolumeMounts[0].Name).To(Equal("loader-payload"))
		Expect(c.VolumeMounts[0].MountPath).To(Equal("/tmp/loader"))
	})

	It("gives each loader its own rate, id, duration and sent file, sharing one start-signal emptyDir", func() {
		pod := &corev1.Pod{}
		b := runtime.NewPodBuilder(pod)
		specs := []LoaderSpec{
			{Name: "loader-0", RatePerSecond: 11, Duration: time.Minute},
			{Name: "loader-1", RatePerSecond: 10, Duration: time.Minute},
			{Name: "loader-2", RatePerSecond: 10, Duration: 90 * time.Second},
		}
		Expect(LoaderVisitor(image, "cm", specs...)(b)).To(Succeed())
		vol := volume(pod, "loader-start")
		Expect(vol).ToNot(BeNil(), "missing start volume: %+v", pod.Spec.Volumes)
		Expect(vol.EmptyDir).ToNot(BeNil())
		Expect(pod.Spec.Containers).To(HaveLen(3))
		wantArgs := [][]string{
			{"--logs-per-second=11", "--loader-id=0", "--duration=60s", "--sent-count-file=/tmp/sent-0"},
			{"--logs-per-second=10", "--loader-id=1", "--duration=60s", "--sent-count-file=/tmp/sent-1"},
			{"--logs-per-second=10", "--loader-id=2", "--duration=90s", "--sent-count-file=/tmp/sent-2"},
		}
		for i, c := range pod.Spec.Containers {
			Expect(c.Args).To(ContainElements(wantArgs[i]), c.Name)
			Expect(c.Args).To(ContainElement("--start-signal-file=/tmp/loader-start/start"), c.Name)
			Expect(c.Args).To(ContainElement("--web-listen-address="), c.Name,
				"loader metrics listener must be disabled: pod containers share one network namespace")
			var mounted bool
			for _, m := range c.VolumeMounts {
				if m.Name == "loader-start" && m.MountPath == "/tmp/loader-start" {
					mounted = true
				}
			}
			Expect(mounted).To(BeTrue(), "%s lacks the start mount: %+v", c.Name, c.VolumeMounts)
		}
		Expect(StartSignalPath).To(Equal("/tmp/loader-start/start"))
	})
})
