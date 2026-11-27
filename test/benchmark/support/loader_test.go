package support

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/openshift/cluster-logging-operator/internal/runtime"
	corev1 "k8s.io/api/core/v1"
)

var _ = Describe("LoaderScript", func() {
	It("waits for start, then emits at rate and stays alive", func() {
		dir := tempDir()
		corpus := filepath.Join(dir, "corpus.log")
		script := filepath.Join(dir, "run.sh")
		body := "alpha " + SeqToken + "\nbeta " + SeqToken + "\ngamma " + SeqToken + "\n"
		Expect(os.WriteFile(corpus, []byte(body), 0644)).To(Succeed())
		Expect(os.WriteFile(script, []byte(LoaderScript()), 0755)).To(Succeed())
		sentFile := filepath.Join("/tmp", "sent-3")
		_ = os.Remove(sentFile)
		startFile := filepath.Join(dir, "start")

		cmd := exec.Command("sh", script)
		cmd.Env = append(os.Environ(), "LINES_PER_SEC=50", "DURATION_SEC=2", "LOADER_ID=3", "CORPUS="+corpus, "START_FILE="+startFile, "TMPDIR="+dir)
		// own process group so the kill below also reaps the script's sleep child
		cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
		outFile := filepath.Join(dir, "out.log")
		f, err := os.Create(outFile)
		Expect(err).ToNot(HaveOccurred())
		DeferCleanup(f.Close)
		cmd.Stdout = f
		Expect(cmd.Start()).To(Succeed())
		done := make(chan error, 1)
		go func() { done <- cmd.Wait() }()
		DeferCleanup(func() {
			_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
			<-done
		})

		// Before the start signal: alive, nothing emitted, no sent file.
		select {
		case err := <-done:
			Fail("script exited while waiting for the start signal: " + errString(err))
		case <-time.After(2500 * time.Millisecond):
		}
		outBytes, _ := os.ReadFile(outFile)
		Expect(outBytes).To(BeEmpty(), "script emitted bytes before %s existed", startFile)
		_, err = os.Stat(sentFile)
		Expect(err).To(HaveOccurred(), "sent file written before the start signal")

		Expect(os.WriteFile(startFile, nil, 0644)).To(Succeed())
		// Release latency (<=1s) + 2s window + final sleep: allow up to 8s.
		deadline := time.Now().Add(8 * time.Second)
		for {
			if _, err := os.Stat(sentFile); err == nil {
				break
			}
			if time.Now().After(deadline) {
				Fail("sent-count file never appeared after the start signal")
			}
			time.Sleep(100 * time.Millisecond)
		}
		select {
		case err := <-done:
			Fail("script exited after emission window (must idle forever): " + errString(err))
		case <-time.After(time.Second):
		}

		outBytes, _ = os.ReadFile(outFile)
		lines := strings.Split(strings.TrimRight(string(outBytes), "\n"), "\n")
		Expect(len(lines)).To(BeNumerically(">=", 50))
		Expect(len(lines)).To(BeNumerically("<=", 150))
		re := regexp.MustCompile(` loader=3 seq=[0-9]+$`)
		var seqs []int
		seen := map[int]bool{}
		for _, l := range lines {
			Expect(re.MatchString(l)).To(BeTrue(), "line does not match: %q", l)
			Expect(l).ToNot(ContainSubstring(SeqToken), "line contains literal token")
			f := strings.Split(l, "seq=")
			n, _ := strconv.Atoi(f[1])
			Expect(seen[n]).To(BeFalse(), "duplicate seq %d", n)
			seen[n] = true
			seqs = append(seqs, n)
		}
		sort.Ints(seqs)
		for i, n := range seqs {
			Expect(n).To(Equal(i), "seqs not contiguous from 0: index %d has %d", i, n)
		}
		got, err := os.ReadFile(sentFile)
		Expect(err).ToNot(HaveOccurred(), "sent-count file missing")
		Expect(strings.TrimSpace(string(got))).To(Equal(strconv.Itoa(len(lines))))
	})
})

func errString(err error) string {
	if err == nil {
		return "<nil>"
	}
	return err.Error()
}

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

var _ = Describe("LoaderVisitor", func() {
	It("adds the corpus volume and a configured loader container", func() {
		pod := &corev1.Pod{}
		b := runtime.NewPodBuilder(pod)
		v := LoaderVisitor("cm", LoaderSpec{Name: "loader-0", RatePerSecond: 1000, Duration: 2 * time.Minute})
		Expect(v(b)).To(Succeed())
		var vol *corev1.Volume
		for i := range pod.Spec.Volumes {
			if pod.Spec.Volumes[i].Name == "loader-corpus" {
				vol = &pod.Spec.Volumes[i]
			}
		}
		Expect(vol).ToNot(BeNil(), "missing configmap volume: %+v", pod.Spec.Volumes)
		Expect(vol.ConfigMap).ToNot(BeNil(), "missing configmap volume: %+v", pod.Spec.Volumes)
		Expect(vol.ConfigMap.Name).To(Equal("cm"))
		Expect(pod.Spec.Containers).To(HaveLen(1))
		c := pod.Spec.Containers[0]
		Expect(c.Name).To(Equal("loader-0"))
		Expect(c.Image).To(Equal(LoaderImage))
		Expect(strings.Join(append(append([]string{}, c.Command...), c.Args...), " ")).To(Equal("sh /tmp/loader/run.sh"))
		env := map[string]string{}
		for _, e := range c.Env {
			env[e.Name] = e.Value
		}
		for k, want := range map[string]string{"LINES_PER_SEC": "1000", "DURATION_SEC": "120", "LOADER_ID": "0", "CORPUS": "/tmp/loader/corpus.log"} {
			Expect(env).To(HaveKeyWithValue(k, want))
		}
		Expect(c.VolumeMounts).To(HaveLen(2))
		Expect(c.VolumeMounts[0].Name).To(Equal("loader-corpus"))
		Expect(c.VolumeMounts[0].MountPath).To(Equal("/tmp/loader"))
	})

	It("shares one start-signal emptyDir across every loader container", func() {
		pod := &corev1.Pod{}
		b := runtime.NewPodBuilder(pod)
		specs := []LoaderSpec{
			{Name: "loader-0", RatePerSecond: 10, Duration: time.Minute},
			{Name: "loader-1", RatePerSecond: 10, Duration: time.Minute},
			{Name: "loader-2", RatePerSecond: 10, Duration: time.Minute},
		}
		Expect(LoaderVisitor("cm", specs...)(b)).To(Succeed())
		var vol *corev1.Volume
		for i := range pod.Spec.Volumes {
			if pod.Spec.Volumes[i].Name == "loader-start" {
				vol = &pod.Spec.Volumes[i]
			}
		}
		Expect(vol).ToNot(BeNil(), "missing start volume: %+v", pod.Spec.Volumes)
		Expect(vol.EmptyDir).ToNot(BeNil())
		Expect(pod.Spec.Containers).To(HaveLen(3))
		for _, c := range pod.Spec.Containers {
			env := map[string]string{}
			for _, e := range c.Env {
				env[e.Name] = e.Value
			}
			Expect(env).To(HaveKeyWithValue("START_FILE", "/tmp/loader-start/start"), c.Name)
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
