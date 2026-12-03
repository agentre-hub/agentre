// gotest 运行 go test -json：边跑边给出可读输出，失败时在日志末尾追加按包、按测试的摘要。
// 退出码就是 go test 的退出码（被信号杀死时为非零，并在摘要里写明信号）；摘要只补信息。
package main

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"sort"
	"strings"
	"sync"
	"syscall"
	"unicode/utf8"
)

// 所有输出上限都是硬边界：单行太长只截断（整行丢弃时计数），每个环按行数和字节数双重限制。
const (
	maxLineBytes          = 4 << 20 // 单行 JSON 上限，超出部分丢弃到行尾
	maxStoredLineBytes    = 2 << 10 // 存进摘要的每行上限
	maxTestOutputLines    = 200
	maxTestOutputBytes    = 64 << 10
	maxPackageOutputLines = 40
	maxPackageOutputBytes = 8 << 10
	maxBuildOutputLines   = 100
	maxBuildOutputBytes   = 16 << 10
	maxStderrLines        = 20
	maxStderrBytes        = 4 << 10
	maxMalformedLines     = 20
)

const summaryHeader = "================ go test failure summary ================"

func writef(w io.Writer, format string, args ...any) {
	_, _ = fmt.Fprintf(w, format, args...)
}

func writeln(w io.Writer, args ...any) {
	_, _ = fmt.Fprintln(w, args...)
}

func writeText(w io.Writer, text string) {
	_, _ = fmt.Fprint(w, text)
}

// lockedWriter 让转发 go test 的 stdout 与 stderr 的两个 goroutine 共用一个目标而不交错。
type lockedWriter struct {
	mu *sync.Mutex
	w  io.Writer
}

func (l lockedWriter) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.w.Write(p)
}

// readLine 读一行（含换行）。超过 maxLineBytes 的部分继续丢弃到行尾并标记 tooLong：
// 一行再长也不会中断后面的流，也不会让整个程序卡住或吃光内存。
func readLine(r *bufio.Reader) (line []byte, tooLong bool, err error) {
	for {
		frag, err := r.ReadSlice('\n')
		if len(frag) > 0 {
			if room := maxLineBytes - len(line); len(frag) > room {
				if room > 0 {
					line = append(line, frag[:room]...)
				}
				tooLong = true
			} else {
				line = append(line, frag...)
			}
		}
		switch {
		case errors.Is(err, bufio.ErrBufferFull):
			continue
		case errors.Is(err, io.EOF):
			if len(line) == 0 {
				return nil, false, io.EOF
			}
			return line, tooLong, nil
		case err != nil:
			return line, tooLong, err
		default:
			return line, tooLong, nil
		}
	}
}

func truncateLine(line string) string {
	if len(line) <= maxStoredLineBytes {
		return line
	}
	cut := line[:maxStoredLineBytes]
	for len(cut) > 0 && !utf8.ValidString(cut) {
		cut = cut[:len(cut)-1]
	}
	return cut + " ...(line truncated)\n"
}

// ring 是有限的行缓冲区：超出条数或字节数时从头丢，并记住丢过。
type ring struct {
	lines    []string
	maxLines int
	maxBytes int
	bytes    int
	dropped  bool
}

func newRing(maxLines, maxBytes int) *ring {
	return &ring{maxLines: maxLines, maxBytes: maxBytes}
}

func (r *ring) add(line string) {
	line = truncateLine(line)
	r.lines = append(r.lines, line)
	r.bytes += len(line)
	for len(r.lines) > r.maxLines || (r.bytes > r.maxBytes && len(r.lines) > 1) {
		r.bytes -= len(r.lines[0])
		r.lines = r.lines[1:]
		r.dropped = true
	}
}

func (r *ring) writeTo(w io.Writer, indent string) {
	if r == nil || len(r.lines) == 0 {
		return
	}
	if r.dropped {
		writef(w, "%s... (earlier lines omitted)\n", indent)
	}
	for _, line := range r.lines {
		writef(w, "%s%s", indent, line)
		if !strings.HasSuffix(line, "\n") {
			writeln(w)
		}
	}
}

type event struct {
	Action      string `json:"Action"`
	Package     string `json:"Package"`
	Test        string `json:"Test"`
	Output      string `json:"Output"`
	ImportPath  string `json:"ImportPath"`
	FailedBuild string `json:"FailedBuild"`
}

type pkgState struct {
	name        string
	started     bool
	result      string // pass / skip / fail；空表示还没报结果
	buildImport string
	failedTests []string
	failedSet   map[string]bool
	running     map[string]bool
	runOrder    []string
	output      *ring
}

func newPkgState(name string) *pkgState {
	return &pkgState{
		name:      name,
		failedSet: map[string]bool{},
		running:   map[string]bool{},
		output:    newRing(maxPackageOutputLines, maxPackageOutputBytes),
	}
}

// unfinished 返回开始过、到包结束都没有报结果的用例（并行用例在包结束时也在这里）。
func (p *pkgState) unfinished() []string {
	out := make([]string, 0, len(p.runOrder))
	for _, test := range p.runOrder {
		if p.running[test] {
			out = append(out, test)
		}
	}
	sort.Strings(out)
	return out
}

// failedLeaves 去掉“失败完全由子用例带出来”的父用例（父用例不再列一次）；
// 父用例自己也有输出时保留，否则会丢掉它自己的失败信息。
func (r *report) failedLeaves(p *pkgState) []string {
	out := make([]string, 0, len(p.failedTests))
	for _, name := range p.failedTests {
		coveredByChild := false
		for _, other := range p.failedTests {
			if strings.HasPrefix(other, name+"/") {
				coveredByChild = true
				break
			}
		}
		if coveredByChild && !r.parentHasOwnOutput(p.name, name) {
			continue
		}
		out = append(out, name)
	}
	sort.Strings(out)
	return out
}

func (r *report) parentHasOwnOutput(pkg, test string) bool {
	b := r.buffers[testKey(pkg, test)]
	if b == nil {
		return false
	}
	for _, line := range b.lines {
		if !isFrameworkLine(line) {
			return true
		}
	}
	return false
}

type report struct {
	pkgs      map[string]*pkgState
	order     []string
	buffers   map[string]*ring // 用例输出，key = pkg + NUL + test
	builds    map[string]*ring // 编译输出，key = ImportPath
	stderr    *ring            // 只有读 stderr 的 goroutine 写
	malformed []string
	dropped   int
	verbose   bool
	out       io.Writer
	errOut    io.Writer
	exitCode  int
	notes     []string // go test 为什么这样结束
}

func newReport(out, errOut io.Writer, verbose bool) *report {
	return &report{
		pkgs:    map[string]*pkgState{},
		buffers: map[string]*ring{},
		builds:  map[string]*ring{},
		stderr:  newRing(maxStderrLines, maxStderrBytes),
		verbose: verbose,
		out:     out,
		errOut:  errOut,
	}
}

func (r *report) pkg(name string) *pkgState {
	if p, ok := r.pkgs[name]; ok {
		return p
	}
	p := newPkgState(name)
	r.pkgs[name] = p
	r.order = append(r.order, name)
	return p
}

func testKey(pkg, test string) string {
	return pkg + "\x00" + test
}

func (r *report) testBuffer(pkg, test string) *ring {
	key := testKey(pkg, test)
	if b, ok := r.buffers[key]; ok {
		return b
	}
	b := newRing(maxTestOutputLines, maxTestOutputBytes)
	r.buffers[key] = b
	return b
}

func (r *report) buildBuffer(importPath string) *ring {
	if b, ok := r.builds[importPath]; ok {
		return b
	}
	b := newRing(maxBuildOutputLines, maxBuildOutputBytes)
	r.builds[importPath] = b
	return b
}

func (r *report) addMalformed(line string) {
	r.malformed = append(r.malformed, truncateLine(line))
	if len(r.malformed) > maxMalformedLines {
		r.malformed = r.malformed[1:]
	}
}

// isTestFrame 是 go test 加在用例前后的框架行，不算“输出”。
func isTestFrame(line string) bool {
	for _, prefix := range []string{"=== RUN   ", "=== PAUSE ", "=== CONT  "} {
		if strings.HasPrefix(line, prefix) {
			return true
		}
	}
	return false
}

// isFrameworkLine 也算上结果行：父用例被失败的子用例顺带标红时，它就只剩这些行。
func isFrameworkLine(line string) bool {
	if isTestFrame(line) {
		return true
	}
	trimmed := strings.TrimLeft(line, " \t")
	for _, prefix := range []string{"--- PASS: ", "--- FAIL: ", "--- SKIP: "} {
		if strings.HasPrefix(trimmed, prefix) {
			return true
		}
	}
	return false
}

func (r *report) consume(raw string) {
	raw = strings.TrimRight(raw, "\r")
	if strings.TrimSpace(raw) == "" {
		return
	}
	var ev event
	if err := json.Unmarshal([]byte(raw), &ev); err != nil {
		r.addMalformed(raw)
		writef(r.errOut, "[gotest] cannot parse go test output: %s\n", truncateLine(raw))
		return
	}

	switch ev.Action {
	case "start":
		r.pkg(ev.Package).started = true
	case "run":
		p := r.pkg(ev.Package)
		if !p.running[ev.Test] {
			p.runOrder = append(p.runOrder, ev.Test)
		}
		p.running[ev.Test] = true
	case "output":
		p := r.pkg(ev.Package)
		if ev.Output == "" {
			return
		}
		// 归到用例名下的行同样是包的最后输出：包失败却没有失败用例时，线索常在这里。
		if !isTestFrame(ev.Output) {
			p.output.add(ev.Output)
		}
		if ev.Test != "" {
			if r.verbose {
				writeText(r.out, ev.Output)
			}
			r.testBuffer(ev.Package, ev.Test).add(ev.Output)
			return
		}
		if r.verbose || (ev.Output != "PASS\n" && strings.TrimSpace(ev.Output) != "") {
			writeText(r.out, ev.Output)
		}
	case "pass", "skip":
		p := r.pkg(ev.Package)
		if ev.Test == "" {
			p.result = ev.Action
			return
		}
		delete(p.running, ev.Test)
		delete(r.buffers, testKey(ev.Package, ev.Test))
	case "fail":
		p := r.pkg(ev.Package)
		if ev.Test == "" {
			p.result = "fail"
			if ev.FailedBuild != "" {
				p.buildImport = ev.FailedBuild
			}
			return
		}
		delete(p.running, ev.Test)
		if !p.failedSet[ev.Test] {
			p.failedSet[ev.Test] = true
			p.failedTests = append(p.failedTests, ev.Test)
		}
		// 和 go test 一样，失败用例的输出此刻打出来；摘要里再给一份。
		if !r.verbose {
			r.buffers[testKey(ev.Package, ev.Test)].writeTo(r.out, "")
		}
	case "build-output":
		r.buildBuffer(ev.ImportPath).add(ev.Output)
		writeText(r.errOut, ev.Output)
	case "build-fail":
		r.buildBuffer(ev.ImportPath)
	}
}

func (r *report) failedPackages() []*pkgState {
	failed := make([]*pkgState, 0, len(r.order))
	for _, name := range r.order {
		p := r.pkgs[name]
		if p.result == "fail" || (p.started && p.result == "") {
			failed = append(failed, p)
		}
	}
	return failed
}

func (r *report) summary() {
	failed := r.failedPackages()
	if len(failed) == 0 && len(r.malformed) == 0 && len(r.notes) == 0 && r.exitCode == 0 {
		return
	}

	writeln(r.out, "\n"+summaryHeader)
	for _, note := range r.notes {
		writeln(r.out, note)
	}
	if r.exitCode != 0 && len(r.notes) == 0 && len(failed) == 0 {
		writef(r.out, "go test exited with code %d\n", r.exitCode)
	}
	if r.dropped > 0 {
		writef(r.out, "dropped %d go test output line(s) longer than %d bytes\n", r.dropped, maxLineBytes)
	}
	for _, line := range r.malformed {
		writef(r.out, "unreadable go test output: %s\n", strings.TrimRight(line, "\n"))
	}
	for _, p := range failed {
		r.writePackage(p)
	}
	if len(failed) == 0 && len(r.stderr.lines) > 0 {
		writeln(r.out, "go test reported no package result; last stderr:")
		r.stderr.writeTo(r.out, "  ")
	}
}

func (r *report) writePackage(p *pkgState) {
	writef(r.out, "FAIL\t%s\n", p.name)
	failed := r.failedLeaves(p)
	for _, test := range failed {
		writef(r.out, "  failed test: %s\n", test)
		r.buffers[testKey(p.name, test)].writeTo(r.out, "    ")
	}
	switch {
	case len(failed) > 0:
	case p.result == "":
		writeln(r.out, "  package never reported a result")
	default:
		writeln(r.out, "  package failed without a failed test")
	}
	unfinished := p.unfinished()
	if len(unfinished) > 0 {
		writef(r.out, "  started but never finished: %s\n", strings.Join(unfinished, ", "))
	} else if len(failed) == 0 {
		writeln(r.out, "  started but never finished: (none recorded)")
	}
	if p.buildImport != "" {
		writef(r.out, "  build failed: %s\n", p.buildImport)
		r.builds[p.buildImport].writeTo(r.out, "    ")
	}
	// 没有失败用例时，包和用例打印过的最后几行就是唯一的线索。
	if len(failed) == 0 && len(p.output.lines) > 0 {
		writeln(r.out, "  last output:")
		p.output.writeTo(r.out, "    ")
	}
	printedUnfinished := false
	for _, test := range unfinished {
		b := r.buffers[testKey(p.name, test)]
		if b == nil || len(b.lines) == 0 {
			continue
		}
		if !printedUnfinished {
			writeln(r.out, "  unfinished test output:")
			printedUnfinished = true
		}
		writef(r.out, "    %s:\n", test)
		b.writeTo(r.out, "      ")
	}
}

func (r *report) readStream(pipe io.Reader) {
	reader := bufio.NewReaderSize(pipe, 64<<10)
	for {
		line, tooLong, err := readLine(reader)
		if len(line) > 0 {
			if tooLong {
				r.dropped++
			} else {
				r.consume(string(line))
			}
		}
		if err != nil {
			if !errors.Is(err, io.EOF) {
				r.addMalformed("cannot read go test output: " + err.Error())
			}
			return
		}
	}
}

func (r *report) readStderr(pipe io.Reader) {
	reader := bufio.NewReaderSize(pipe, 64<<10)
	for {
		line, tooLong, err := readLine(reader)
		if len(line) > 0 {
			text := string(line)
			if tooLong {
				text = truncateLine(text)
			}
			r.stderr.add(text)
			writeText(r.errOut, text)
		}
		if err != nil {
			return
		}
	}
}

func (r *report) abort(err error) int {
	r.notes = append(r.notes, err.Error())
	r.exitCode = 1
	writef(r.errOut, "[gotest] %s\n", err)
	r.summary()
	return 1
}

func isVerbose(args []string) bool {
	for _, arg := range args {
		switch arg {
		case "-v", "--v", "-test.v":
			return true
		}
	}
	return false
}

// goTestArgs 组装 `go test` 的参数：-json 总要加，而 -C 必须是 test 之后的第一个 flag。
func goTestArgs(args []string) []string {
	var dirFlag []string
	rest := make([]string, 0, len(args))
	for i := 0; i < len(args); i++ {
		switch {
		case args[i] == "-C" && i+1 < len(args):
			dirFlag = []string{"-C", args[i+1]}
			i++
		case strings.HasPrefix(args[i], "-C="):
			dirFlag = []string{args[i]}
		default:
			rest = append(rest, args[i])
		}
	}
	out := append([]string{"test"}, dirFlag...)
	out = append(out, "-json")
	return append(out, rest...)
}

// forwardSignals 把收到的信号转给 go test，让它自己收尾；第二个信号直接杀掉它，第三个按默认
// 行为结束 gotest。交回的函数停止转发，并给出收到过的信号。
func forwardSignals(signals chan os.Signal, child *os.Process) func() []string {
	var received []string
	stop, done := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(done)
		for {
			select {
			case <-stop:
				for { // 已经送到、还没来得及读的信号也要写进摘要
					select {
					case sig := <-signals:
						received = append(received, sig.String())
					default:
						return
					}
				}
			case sig := <-signals:
				received = append(received, sig.String())
				if len(received) == 1 {
					_ = child.Signal(sig)
					continue
				}
				_ = child.Kill()
				signal.Reset(os.Interrupt, syscall.SIGTERM)
			}
		}
	}()
	return func() []string {
		close(stop)
		<-done
		return received
	}
}

// runIn 跑一次 go test -json，返回它的退出码。name/dir/env 只用于测试注入。
func runIn(name string, args []string, dir string, stdout, stderr io.Writer, env []string) int {
	var writeMu sync.Mutex
	rep := newReport(lockedWriter{&writeMu, stdout}, lockedWriter{&writeMu, stderr}, isVerbose(args))

	//nolint:gosec // G204: 本工具的职责就是用开发者给的参数运行 go test，命令名是写死的 "go"。
	cmd := exec.Command(name, goTestArgs(args)...)
	cmd.Dir = dir
	if env != nil {
		cmd.Env = env
	}

	stdoutPipe, err := cmd.StdoutPipe()
	if err != nil {
		return rep.abort(fmt.Errorf("cannot read go test stdout: %w", err))
	}
	stderrPipe, err := cmd.StderrPipe()
	if err != nil {
		return rep.abort(fmt.Errorf("cannot read go test stderr: %w", err))
	}
	// 先接住信号再启动：用例可能把信号发给整个进程组，gotest 跟着死就没有摘要了。
	signals := make(chan os.Signal, 4)
	signal.Notify(signals, os.Interrupt, syscall.SIGTERM)
	defer signal.Stop(signals)
	if err := cmd.Start(); err != nil {
		return rep.abort(fmt.Errorf("cannot start go test: %w", err))
	}

	stopForwarding := forwardSignals(signals, cmd.Process)

	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		rep.readStream(stdoutPipe)
	}()
	go func() {
		defer wg.Done()
		rep.readStderr(stderrPipe)
	}()
	wg.Wait()

	code := 0
	waitErr := cmd.Wait()
	if received := stopForwarding(); len(received) > 0 {
		rep.notes = append(rep.notes, "gotest received signal: "+strings.Join(received, ", "))
	}
	if waitErr != nil {
		var exitErr *exec.ExitError
		if !errors.As(waitErr, &exitErr) {
			rep.notes = append(rep.notes, "go test did not finish: "+waitErr.Error())
			code = 1
		} else if exitErr.ExitCode() >= 0 {
			code = exitErr.ExitCode()
		} else {
			// 被信号杀死：没有退出码可用，用 1 让目标停下，并写明是哪个信号。
			rep.notes = append(rep.notes, "go test was killed by a signal: "+exitErr.String())
			code = 1
		}
	}
	rep.exitCode = code
	rep.summary()
	return code
}

func main() {
	os.Exit(runIn("go", os.Args[1:], "", os.Stdout, os.Stderr, nil))
}
