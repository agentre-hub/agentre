package main

import (
	"bytes"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// writeFixtureModule 在临时目录里建一个只用标准库的小 module：不联网，也不受本仓 go.mod 影响。
func writeFixtureModule(t *testing.T, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	writeFixtureFile(t, filepath.Join(dir, "go.mod"), "module example.com/gotestfixture\n\ngo 1.27\n")
	for name, body := range files {
		writeFixtureFile(t, filepath.Join(dir, name), body)
	}
	return dir
}

func writeFixtureFile(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

// fixtureEnv 让子 go 固定用本机工具链、不走工作区，并允许在无 go.sum 的临时 module 里解析依赖。
func fixtureEnv() []string {
	return append(os.Environ(), "GOWORK=off", "GOFLAGS=-mod=mod", "GOTOOLCHAIN=local")
}

func runFixture(t *testing.T, dir string, args ...string) (int, string, string) {
	t.Helper()
	var stdout, stderr bytes.Buffer
	code := runIn("go", args, dir, &stdout, &stderr, fixtureEnv())
	return code, stdout.String(), stderr.String()
}

// failureSummary 取日志末尾的摘要；没有摘要说明“失败时补摘要”这条行为缺失。
func failureSummary(t *testing.T, stdout, stderr string) string {
	t.Helper()
	at := strings.LastIndex(stdout, "go test failure summary")
	if at < 0 {
		t.Fatalf("stdout has no failure summary\nstdout:\n%s\nstderr:\n%s", stdout, stderr)
	}
	return stdout[at:]
}

func hasLine(text, want string) bool {
	for _, line := range strings.Split(text, "\n") {
		if strings.TrimRight(line, "\r") == want {
			return true
		}
	}
	return false
}

func TestRunInPassingModulePrintsReadableOutputAndWritesCoverProfile(t *testing.T) {
	dir := writeFixtureModule(t, map[string]string{
		"pass/p_test.go": `package pass

import "testing"

func TestPass(t *testing.T) {
	t.Log("hidden pass output")
}
`,
	})
	code, stdout, stderr := runFixture(t, dir, "-count=1", "-coverprofile=coverage.out", "./...")
	if code != 0 {
		t.Fatalf("exit code = %d, want 0\nstdout:\n%s\nstderr:\n%s", code, stdout, stderr)
	}
	if !strings.Contains(stdout, "example.com/gotestfixture/pass") || !strings.Contains(stdout, "ok") {
		t.Errorf("stdout does not report the package result:\n%s", stdout)
	}
	if strings.Contains(stdout, `"Action"`) {
		t.Errorf("stdout is the raw JSON stream, not readable output:\n%s", stdout)
	}
	if strings.Contains(stdout, "go test failure summary") {
		t.Errorf("a passing run has a failure summary:\n%s", stdout)
	}
	if strings.Contains(stdout, "hidden pass output") {
		t.Errorf("output of a passing test is printed:\n%s", stdout)
	}
	if _, err := os.Stat(filepath.Join(dir, "coverage.out")); err != nil {
		t.Errorf("coverage profile was not written: %v", err)
	}
}

// 一次运行覆盖每一种失败形态：普通失败、失败的子用例、编译失败、panic、
// 用例里 os.Exit、用例进程被杀，同时有一个只失败一个包的对照。
func TestRunInFailureSummaryNamesEveryFailureShape(t *testing.T) {
	dir := writeFixtureModule(t, map[string]string{
		"pass/p_test.go": `package pass

import "testing"

func TestPass(t *testing.T) {}
`,
		"fail/p_test.go": `package fail

import "testing"

func TestFail(t *testing.T) { t.Error("fail boom") }

func TestSub(t *testing.T) {
	t.Run("child", func(t *testing.T) { t.Fatal("sub boom") })
}

func TestSubWithOwnError(t *testing.T) {
	t.Run("child", func(t *testing.T) { t.Fatal("nested boom") })
	t.Error("parent boom")
}
`,
		"buildfail/b.go": `package buildfail

func broken() { missingSymbol }
`,
		"panicpkg/p_test.go": `package panicpkg

import "testing"

func TestPanic(t *testing.T) { panic("panic boom") }
`,
		"exitpkg/p_test.go": `package exitpkg

import (
	"os"
	"testing"
)

func TestExits(t *testing.T) { os.Exit(3) }

func TestNever(t *testing.T) {}
`,
		"kill/p_test.go": `package kill

import (
	"os"
	"syscall"
	"testing"
)

func TestKill(t *testing.T) {
	_ = syscall.Kill(os.Getpid(), syscall.SIGKILL)
}
`,
	})
	code, stdout, stderr := runFixture(t, dir, "-count=1", "./...")
	if code != 1 {
		t.Fatalf("exit code = %d, want 1\nstdout:\n%s\nstderr:\n%s", code, stdout, stderr)
	}
	summary := failureSummary(t, stdout, stderr)

	for _, want := range []string{
		"FAIL\texample.com/gotestfixture/fail",
		"  failed test: TestFail",
		"fail boom",
		"  failed test: TestSub/child",
		"sub boom",
		// 父用例自己也有失败时不能因为子用例被去重掉。
		"  failed test: TestSubWithOwnError",
		"parent boom",
		"  failed test: TestSubWithOwnError/child",
		"nested boom",
		"FAIL\texample.com/gotestfixture/buildfail",
		"undefined: missingSymbol",
		"FAIL\texample.com/gotestfixture/panicpkg",
		"  failed test: TestPanic",
		"panic boom",
		"FAIL\texample.com/gotestfixture/exitpkg",
		"  package failed without a failed test",
		"  started but never finished: TestExits",
		"FAIL\texample.com/gotestfixture/kill",
		"  started but never finished: TestKill",
		"signal: killed",
	} {
		if !strings.Contains(summary, want) {
			t.Errorf("summary does not contain %q\nsummary:\n%s", want, summary)
		}
	}
	// 子用例失败会顺带把父用例标成失败；父用例不该再列一次。
	if hasLine(summary, "  failed test: TestSub") {
		t.Errorf("summary lists the parent of a failed subtest twice:\n%s", summary)
	}
	// 只失败其中的一个包时，通过的那个包不能出现在摘要里。
	if strings.Contains(summary, "FAIL\texample.com/gotestfixture/pass") {
		t.Errorf("summary lists a passing package:\n%s", summary)
	}
}

// gomock 的形状：某个已通过的用例在别的用例运行期间被 Fatalf，panic 被 recover，
// 包失败却没有失败的用例；线索只剩包和用例打印过的最后几行。
func TestRunInFailureAfterItsTestFinishedKeepsTheTestOutput(t *testing.T) {
	dir := writeFixtureModule(t, map[string]string{
		"late/p_test.go": `package late

import (
	"fmt"
	"testing"
)

var (
	release = make(chan struct{})
	printed = make(chan struct{})
)

func TestFinished(t *testing.T) {
	go func() {
		defer func() {
			_ = recover()
			close(printed)
		}()
		<-release
		fmt.Println("gomock: missing call(s) to *mock.Do()")
		t.Fatalf("gomock: missing call(s) to *mock.Do()")
	}()
	t.Log("controller finished early")
}

// 等晚到的失败真的发生再结束，不靠 sleep 撞时序。
func TestTriggersLateFailure(t *testing.T) {
	close(release)
	<-printed
}
`,
	})
	code, stdout, stderr := runFixture(t, dir, "-count=1", "./...")
	if code != 1 {
		t.Fatalf("exit code = %d, want 1\nstdout:\n%s\nstderr:\n%s", code, stdout, stderr)
	}
	summary := failureSummary(t, stdout, stderr)
	for _, want := range []string{
		"FAIL\texample.com/gotestfixture/late",
		"  package failed without a failed test",
		"gomock: missing call(s) to *mock.Do()",
		"controller finished early",
	} {
		if !strings.Contains(summary, want) {
			t.Errorf("summary does not contain %q\nsummary:\n%s", want, summary)
		}
	}
	if strings.Contains(summary, "  failed test:") {
		t.Errorf("summary invents a failed test:\n%s", summary)
	}
}

func TestRunInDashCRunsInTheNamedDirectory(t *testing.T) {
	dir := writeFixtureModule(t, map[string]string{
		"pass/p_test.go": `package pass

import "testing"

func TestPass(t *testing.T) {}
`,
		"fail/p_test.go": `package fail

import "testing"

func TestFail(t *testing.T) { t.Error("-C fail boom") }
`,
	})
	outside := t.TempDir()

	code, stdout, stderr := runFixture(t, outside, "-C", dir, "-count=1", "./pass/...")
	if code != 0 {
		t.Fatalf("-C run exit code = %d, want 0\nstdout:\n%s\nstderr:\n%s", code, stdout, stderr)
	}
	if !strings.Contains(stdout, "example.com/gotestfixture/pass") {
		t.Errorf("-C run did not report the package in %s:\n%s", dir, stdout)
	}

	code, stdout, stderr = runFixture(t, outside, "-C", dir, "-count=1", "./fail/...")
	if code != 1 {
		t.Fatalf("-C failing run exit code = %d, want 1\nstdout:\n%s\nstderr:\n%s", code, stdout, stderr)
	}
	summary := failureSummary(t, stdout, stderr)
	for _, want := range []string{"FAIL\texample.com/gotestfixture/fail", "failed test: TestFail", "-C fail boom"} {
		if !strings.Contains(summary, want) {
			t.Errorf("summary does not contain %q\nsummary:\n%s", want, summary)
		}
	}
}

func TestRunInReportsAChildThatCannotStart(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "no-such-go-binary")
	var stdout, stderr bytes.Buffer
	code := runIn(missing, []string{"./..."}, "", &stdout, &stderr, fixtureEnv())
	if code != 1 {
		t.Fatalf("exit code = %d, want 1\nstdout:\n%s\nstderr:\n%s", code, stdout.String(), stderr.String())
	}
	combined := stdout.String() + stderr.String()
	for _, want := range []string{"cannot start go test", "no-such-go-binary"} {
		if !strings.Contains(combined, want) {
			t.Errorf("output does not contain %q:\n%s", want, combined)
		}
	}
}

// 一条几 MB 的普通输出行不能卡住或中断整个流：同一包后面的失败用例仍要出现在摘要里，
// 而且输出总量必须是有限的。
func TestRunInLongOutputLinesDoNotStopTheStream(t *testing.T) {
	dir := writeFixtureModule(t, map[string]string{
		"long/p_test.go": `package long

import (
	"fmt"
	"strings"
	"testing"
)

func TestA_HugeOutputLine(t *testing.T) {
	fmt.Println(strings.Repeat("x", 1<<20))
	t.Error("after the huge line")
}

func TestZ_StillRuns(t *testing.T) {
	t.Error("still running after the huge line")
}
`,
		"huge/p_test.go": `package huge

import (
	"fmt"
	"strings"
	"testing"
)

func TestA_OutputDropped(t *testing.T) {
	fmt.Println(strings.Repeat("y", 5<<20))
	t.Error("after the dropped line")
}
`,
	})
	code, stdout, stderr := runFixture(t, dir, "-count=1", "./...")
	if code != 1 {
		t.Fatalf("exit code = %d, want 1\nstdout:\n%s\nstderr:\n%s", code, stdout, stderr)
	}
	summary := failureSummary(t, stdout, stderr)
	for _, want := range []string{
		"FAIL\texample.com/gotestfixture/long",
		"  failed test: TestA_HugeOutputLine",
		"  failed test: TestZ_StillRuns",
		"still running after the huge line",
		"FAIL\texample.com/gotestfixture/huge",
		"  failed test: TestA_OutputDropped",
		"after the dropped line",
	} {
		if !strings.Contains(summary, want) {
			t.Errorf("summary does not contain %q\nsummary:\n%s", want, summary)
		}
	}
	if len(stdout) > 512<<10 {
		t.Errorf("stdout is not bounded: %d bytes", len(stdout))
	}
}

// 一行超过读取上限的 JSON 只丢这一行；一行在读取上限之内、但超过存储上限的输出只截断。
// 两种情况后面的流都还在，退出码也不受影响。
func TestRunInVeryLongJSONLinesAreDroppedOrTruncated(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("假 go 是一段 /bin/sh 脚本")
	}
	dir := t.TempDir()
	fakeGo := filepath.Join(dir, "go")
	writeFixtureFile(t, fakeGo, `#!/bin/sh
printf '%s\n' '{"Action":"start","Package":"example.com/rec/long"}'
printf '%s\n' '{"Action":"run","Package":"example.com/rec/long","Test":"TestLong"}'
printf '{"Action":"output","Package":"example.com/rec/long","Test":"TestLong","Output":"'
head -c 5000000 /dev/zero | tr '\0' 'y'
printf '"}\n'
printf '{"Action":"output","Package":"example.com/rec/long","Test":"TestLong","Output":"'
head -c 3000000 /dev/zero | tr '\0' 'z'
printf '"}\n'
printf '%s\n' '{"Action":"output","Package":"example.com/rec/long","Test":"TestLong","Output":"after both lines\n"}'
printf '%s\n' '{"Action":"fail","Package":"example.com/rec/long","Test":"TestLong"}'
printf '%s\n' '{"Action":"fail","Package":"example.com/rec/long"}'
exit 1
`)
	if err := os.Chmod(fakeGo, 0o755); err != nil {
		t.Fatal(err)
	}

	var stdout, stderr bytes.Buffer
	code := runIn(fakeGo, []string{"./..."}, dir, &stdout, &stderr, fixtureEnv())
	if code != 1 {
		t.Fatalf("exit code = %d, want 1\nstdout:\n%s\nstderr:\n%s", code, stdout.String(), stderr.String())
	}
	summary := failureSummary(t, stdout.String(), stderr.String())
	for _, want := range []string{
		"FAIL\texample.com/rec/long",
		"  failed test: TestLong",
		"dropped 1 go test output line",
		"...(line truncated)",
		"after both lines",
	} {
		if !strings.Contains(summary, want) {
			t.Errorf("summary does not contain %q\nsummary:\n%s", want, summary)
		}
	}
	if len(stdout.String()) > 128<<10 {
		t.Errorf("stdout is not bounded: %d bytes", len(stdout.String()))
	}
}

// 摘要永远不改退出码：go test 自己说 0 就是 0，哪怕它的输出根本读不懂。
func TestRunInMalformedStreamDoesNotChangeTheChildExitCode(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("假 go 是一段 /bin/sh 脚本")
	}
	dir := t.TempDir()
	fakeGo := filepath.Join(dir, "go")
	writeFixtureFile(t, fakeGo, `#!/bin/sh
printf '%s\n' 'this is not JSON'
exit 0
`)
	if err := os.Chmod(fakeGo, 0o755); err != nil {
		t.Fatal(err)
	}

	var stdout, stderr bytes.Buffer
	code := runIn(fakeGo, []string{"./..."}, dir, &stdout, &stderr, fixtureEnv())
	if code != 0 {
		t.Fatalf("exit code = %d, want the child's 0 (the summary must not change it)\nstdout:\n%s\nstderr:\n%s",
			code, stdout.String(), stderr.String())
	}
	summary := failureSummary(t, stdout.String(), stderr.String())
	if !strings.Contains(summary, "unreadable go test output: this is not JSON") {
		t.Errorf("summary does not report the unreadable line:\n%s", summary)
	}
}

// 记录下来的 go test -json 事件流（用假 go 喂进去）：参数顺序、退出码原样传递、
// 失败用例自己的输出、包失败却没有失败用例、编译失败，都只看摘要。
func TestRunInRecordedStreamKeepsTheChildExitCodeAndSummarises(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("假 go 是一段 /bin/sh 脚本")
	}
	dir := t.TempDir()
	fakeGo := filepath.Join(dir, "go")
	writeFixtureFile(t, fakeGo, `#!/bin/sh
printf '%s\n' "$@" > args.txt
printf '%s\n' '{"Action":"start","Package":"example.com/rec/fail"}'
printf '%s\n' '{"Action":"run","Package":"example.com/rec/fail","Test":"TestFail"}'
printf '%s\n' '{"Action":"output","Package":"example.com/rec/fail","Test":"TestFail","Output":"=== RUN   TestFail\n"}'
printf '%s\n' '{"Action":"output","Package":"example.com/rec/fail","Test":"TestFail","Output":"    p_test.go:7: recorded boom\n"}'
printf '%s\n' '{"Action":"fail","Package":"example.com/rec/fail","Test":"TestFail"}'
printf '%s\n' '{"Action":"fail","Package":"example.com/rec/fail"}'
printf '%s\n' '{"Action":"start","Package":"example.com/rec/late"}'
printf '%s\n' '{"Action":"run","Package":"example.com/rec/late","Test":"TestUnfinished"}'
printf '%s\n' '{"Action":"output","Package":"example.com/rec/late","Test":"TestUnfinished","Output":"inside the unfinished test\n"}'
printf '%s\n' '{"Action":"fail","Package":"example.com/rec/late"}'
printf '%s\n' '{"ImportPath":"example.com/rec/broken","Action":"build-output","Output":"broken.go:3:2: undefined: missingSymbol\n"}'
printf '%s\n' '{"ImportPath":"example.com/rec/broken","Action":"build-fail"}'
printf '%s\n' '{"Action":"fail","Package":"example.com/rec/broken","FailedBuild":"example.com/rec/broken"}'
exit 7
`)
	if err := os.Chmod(fakeGo, 0o755); err != nil {
		t.Fatal(err)
	}

	var stdout, stderr bytes.Buffer
	code := runIn(fakeGo, []string{"-C", "some/dir", "-count=1", "./..."}, dir, &stdout, &stderr, fixtureEnv())
	if code != 7 {
		t.Fatalf("exit code = %d, want the child's 7 (the summary must not change it)\nstdout:\n%s\nstderr:\n%s",
			code, stdout.String(), stderr.String())
	}

	args, err := os.ReadFile(filepath.Join(dir, "args.txt")) //nolint:gosec // G304: dir 是本测试的 t.TempDir。
	if err != nil {
		t.Fatal(err)
	}
	if want := "test\n-C\nsome/dir\n-json\n-count=1\n./...\n"; string(args) != want {
		t.Errorf("child args = %q, want %q (-C must stay the first flag after test)", string(args), want)
	}

	summary := failureSummary(t, stdout.String(), stderr.String())
	for _, want := range []string{
		"FAIL\texample.com/rec/fail",
		"  failed test: TestFail",
		"recorded boom",
		"FAIL\texample.com/rec/late",
		"  package failed without a failed test",
		"  started but never finished: TestUnfinished",
		"inside the unfinished test",
		"FAIL\texample.com/rec/broken",
		"undefined: missingSymbol",
	} {
		if !strings.Contains(summary, want) {
			t.Errorf("summary does not contain %q\nsummary:\n%s", want, summary)
		}
	}
}

func TestRunInNamesTheSignalWhenGoTestIsKilled(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows 没有 POSIX 信号")
	}
	dir := t.TempDir()
	fakeGo := filepath.Join(dir, "go")
	writeFixtureFile(t, fakeGo, "#!/bin/sh\nkill -KILL $$\n")
	if err := os.Chmod(fakeGo, 0o755); err != nil {
		t.Fatal(err)
	}

	var stdout, stderr bytes.Buffer
	code := runIn(fakeGo, []string{"./..."}, dir, &stdout, &stderr, fixtureEnv())
	if code == 0 {
		t.Fatalf("exit code = 0, want non-zero when go test is killed\nstdout:\n%s", stdout.String())
	}
	combined := stdout.String() + stderr.String()
	if !strings.Contains(combined, "signal") || !strings.Contains(combined, "killed") {
		t.Fatalf("output does not name the signal that killed go test:\n%s", combined)
	}
}
