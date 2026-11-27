package support

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/openshift/cluster-logging-operator/internal/runtime"
	corev1 "k8s.io/api/core/v1"
)

func TestLoaderScriptEmitsAtRateAndStaysAlive(t *testing.T) {
	dir := t.TempDir()
	corpus := filepath.Join(dir, "corpus.log")
	script := filepath.Join(dir, "run.sh")
	body := "alpha " + SeqToken + "\nbeta " + SeqToken + "\ngamma " + SeqToken + "\n"
	if err := os.WriteFile(corpus, []byte(body), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(script, []byte(LoaderScript()), 0755); err != nil {
		t.Fatal(err)
	}
	_ = os.Remove("/tmp/sent-3")
	cmd := exec.Command("sh", script)
	cmd.Env = append(os.Environ(), "LINES_PER_SEC=50", "DURATION_SEC=2", "LOADER_ID=3", "CORPUS="+corpus, "TMPDIR="+dir)
	// stdout goes to a file (not a pipe) so the orphaned sleep child cannot block Wait after kill
	outFile := filepath.Join(dir, "out.log")
	f, err := os.Create(outFile)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	cmd.Stdout = f
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()

	select {
	case err := <-done:
		t.Fatalf("script exited after emission window (must idle forever): %v", err)
	case <-time.After(4 * time.Second):
	}
	// still alive: kill it (also kills only sh; sleep child is orphaned but harmless)
	_ = cmd.Process.Kill()
	<-done

	outBytes, _ := os.ReadFile(outFile)
	lines := strings.Split(strings.TrimRight(string(outBytes), "\n"), "\n")
	if len(lines) < 50 || len(lines) > 150 {
		t.Fatalf("expected 50..150 lines, got %d", len(lines))
	}
	re := regexp.MustCompile(` loader=3 seq=[0-9]+$`)
	var seqs []int
	seen := map[int]bool{}
	for _, l := range lines {
		if !re.MatchString(l) {
			t.Fatalf("line does not match: %q", l)
		}
		if strings.Contains(l, SeqToken) {
			t.Fatalf("line contains literal token: %q", l)
		}
		f := strings.Split(l, "seq=")
		n, _ := strconv.Atoi(f[1])
		if seen[n] {
			t.Fatalf("duplicate seq %d", n)
		}
		seen[n] = true
		seqs = append(seqs, n)
	}
	sort.Ints(seqs)
	for i, n := range seqs {
		if i != n {
			t.Fatalf("seqs not contiguous from 0: index %d has %d", i, n)
		}
	}
	got, err := os.ReadFile(filepath.Join("/tmp", "sent-3"))
	if err != nil {
		t.Fatalf("sent-count file missing: %v", err)
	}
	if strings.TrimSpace(string(got)) != strconv.Itoa(len(lines)) {
		t.Fatalf("sent file %q != emitted lines %d", got, len(lines))
	}
}

func TestDivideRate(t *testing.T) {
	cases := []struct {
		total, n int
		want     []int
	}{
		{6000, 4, []int{1500, 1500, 1500, 1500}},
		{6001, 4, []int{1501, 1500, 1500, 1500}},
		{10, 1, []int{10}},
	}
	for _, c := range cases {
		got := DivideRate(c.total, c.n)
		if len(got) != len(c.want) {
			t.Fatalf("DivideRate(%d,%d)=%v want %v", c.total, c.n, got, c.want)
		}
		for i := range got {
			if got[i] != c.want[i] {
				t.Fatalf("DivideRate(%d,%d)=%v want %v", c.total, c.n, got, c.want)
			}
		}
	}
}

func TestParseCount(t *testing.T) {
	if n, err := ParseCount("123\n"); err != nil || n != 123 {
		t.Fatalf("got %d, %v", n, err)
	}
	if n, err := ParseCount("0"); err != nil || n != 0 {
		t.Fatalf("got %d, %v", n, err)
	}
	if _, err := ParseCount("abc"); err == nil {
		t.Fatal("expected error")
	}
}

func TestParseCountEmptyAndMissing(t *testing.T) {
	dir := t.TempDir()
	empty := filepath.Join(dir, "empty.log")
	if err := os.WriteFile(empty, nil, 0644); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{filepath.Join(dir, "missing.log"), empty} {
		out, err := exec.Command("sh", "-c", CountCommand(p)).Output()
		if err != nil {
			t.Fatalf("%s: %v", p, err)
		}
		n, err := ParseCount(string(out))
		if err != nil || n != 0 {
			t.Fatalf("%s: got %d, %v", p, n, err)
		}
	}
	// duplicates and extra text collapse to unique pairs
	f := filepath.Join(dir, "dups.log")
	_ = os.WriteFile(f, []byte("x loader=0 seq=1\nx loader=0 seq=1\ny loader=1 seq=1\n"), 0644)
	out, _ := exec.Command("sh", "-c", CountCommand(f)).Output()
	if n, _ := ParseCount(string(out)); n != 2 {
		t.Fatalf("expected 2 unique pairs, got %d", n)
	}
}

func TestLoaderVisitor(t *testing.T) {
	pod := &corev1.Pod{}
	b := runtime.NewPodBuilder(pod)
	v := LoaderVisitor("cm", LoaderSpec{Name: "loader-0", RatePerSecond: 1000, Duration: 2 * time.Minute})
	if err := v(b); err != nil {
		t.Fatal(err)
	}
	var vol *corev1.Volume
	for i := range pod.Spec.Volumes {
		if pod.Spec.Volumes[i].Name == "loader-corpus" {
			vol = &pod.Spec.Volumes[i]
		}
	}
	if vol == nil || vol.ConfigMap == nil || vol.ConfigMap.Name != "cm" {
		t.Fatalf("missing configmap volume: %+v", pod.Spec.Volumes)
	}
	if len(pod.Spec.Containers) != 1 {
		t.Fatalf("expected 1 container, got %d", len(pod.Spec.Containers))
	}
	c := pod.Spec.Containers[0]
	if c.Name != "loader-0" || c.Image != LoaderImage {
		t.Fatalf("unexpected container %s %s", c.Name, c.Image)
	}
	if strings.Join(append(append([]string{}, c.Command...), c.Args...), " ") != "sh /tmp/loader/run.sh" {
		t.Fatalf("unexpected cmd %v %v", c.Command, c.Args)
	}
	env := map[string]string{}
	for _, e := range c.Env {
		env[e.Name] = e.Value
	}
	for k, want := range map[string]string{"LINES_PER_SEC": "1000", "DURATION_SEC": "120", "LOADER_ID": "0", "CORPUS": "/tmp/loader/corpus.log"} {
		if env[k] != want {
			t.Fatalf("env %s=%q want %q", k, env[k], want)
		}
	}
	if len(c.VolumeMounts) != 1 || c.VolumeMounts[0].Name != "loader-corpus" || c.VolumeMounts[0].MountPath != "/tmp/loader" {
		t.Fatalf("unexpected mounts %+v", c.VolumeMounts)
	}
}
