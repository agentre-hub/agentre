import { readFileSync, writeFileSync } from "node:fs";
import { join } from "node:path";

const IMPORT_INJECTION_POINT = '\t"os"\n';
const IMPORT_REPLACEMENT = '\t"os"\n\t"os/exec"\n';
const FAILURE_INJECTION_POINT = "\t\t// 超长思考流接缝(e2e-long-thinking:<runes>):先流式发一大段 thinking,再发短文本";
const OVERLAY_BRANCHES = `\t\tif reason, found := parseOnePartDirective(req.UserText, "e2e-runtime-fail:"); found {
\t\t\tselect {
\t\t\tcase <-ctx.Done():
\t\t\t\treturn
\t\t\tcase out <- agentruntime.ErrorEvent{Err: fmt.Errorf("e2e-runtime-failure: %s", reason)}:
\t\t\t}
\t\t\treturn
\t\t}
\t\t// 会话内执行真实 agrctl 二进制接缝(e2e-exec-agrctl:<spec-json-path>):带上本轮会话凭证跑真子进程。
\t\tif specPath, found := parseOnePartDirective(req.UserText, "e2e-exec-agrctl:"); found {
\t\t\trawSpec, err := os.ReadFile(specPath)
\t\t\tif err != nil {
\t\t\t\tselect {
\t\t\t\tcase <-ctx.Done():
\t\t\t\tcase out <- agentruntime.ErrorEvent{Err: fmt.Errorf("e2e-exec-agrctl read spec: %w", err)}:
\t\t\t\t}
\t\t\t\treturn
\t\t\t}
\t\t\tvar spec struct {
\t\t\t\tBin     string   \`json:"bin"\`
\t\t\t\tArgs    []string \`json:"args"\`
\t\t\t\tCwd     string   \`json:"cwd"\`
\t\t\t\tOutFile string   \`json:"outFile"\`
\t\t\t}
\t\t\tif err := json.Unmarshal(rawSpec, &spec); err != nil {
\t\t\t\tselect {
\t\t\t\tcase <-ctx.Done():
\t\t\t\tcase out <- agentruntime.ErrorEvent{Err: fmt.Errorf("e2e-exec-agrctl decode spec: %w", err)}:
\t\t\t\t}
\t\t\t\treturn
\t\t\t}
\t\t\tctl := req.CtlCredentials()
\t\t\tif !ctl.Injectable() {
\t\t\t\tselect {
\t\t\t\tcase <-ctx.Done():
\t\t\t\tcase out <- agentruntime.ErrorEvent{Err: fmt.Errorf("e2e-exec-agrctl: missing session ctl credentials")}:
\t\t\t\t}
\t\t\t\treturn
\t\t\t}
\t\t\tcmd := exec.CommandContext(ctx, spec.Bin, spec.Args...)
\t\t\tif spec.Cwd != "" {
\t\t\t\tcmd.Dir = spec.Cwd
\t\t\t} else if req.Cwd != "" {
\t\t\t\tcmd.Dir = req.Cwd
\t\t\t}
\t\t\tcmd.Env = append(os.Environ(),
\t\t\t\t"AGENTRE_CTL_ENDPOINT="+ctl.Endpoint,
\t\t\t\t"AGENTRE_CTL_TOKEN="+ctl.Token,
\t\t\t)
\t\t\tvar stdout, stderr bytes.Buffer
\t\t\tcmd.Stdout = &stdout
\t\t\tcmd.Stderr = &stderr
\t\t\trunErr := cmd.Run()
\t\t\texitCode := 0
\t\t\tif runErr != nil {
\t\t\t\tif ee, ok := runErr.(*exec.ExitError); ok {
\t\t\t\t\texitCode = ee.ExitCode()
\t\t\t\t} else {
\t\t\t\t\texitCode = -1
\t\t\t\t}
\t\t\t}
\t\t\tif spec.OutFile != "" {
\t\t\t\tresBytes, _ := json.Marshal(map[string]any{
\t\t\t\t\t"exitCode": exitCode,
\t\t\t\t\t"stdout":   stdout.String(),
\t\t\t\t\t"stderr":   stderr.String(),
\t\t\t\t})
\t\t\t\t_ = os.WriteFile(spec.OutFile, resBytes, 0o600)
\t\t\t}
\t\t\tselect {
\t\t\tcase <-ctx.Done():
\t\t\t\treturn
\t\t\tcase out <- agentruntime.TextDelta{Text: fmt.Sprintf("e2e-agrctl-done: exit=%d", exitCode)}:
\t\t\t}
\t\t\tselect {
\t\t\tcase <-ctx.Done():
\t\t\t\treturn
\t\t\tcase out <- agentruntime.Done{}:
\t\t\t}
\t\t\treturn
\t\t}
\t\t// 保持轮次运行中的接缝(e2e-hold:<release-file>):直到文件出现或被取消才收尾。
\t\tif releasePath, found := parseOnePartDirective(req.UserText, "e2e-hold:"); found {
\t\t\tselect {
\t\t\tcase <-ctx.Done():
\t\t\t\treturn
\t\t\tcase out <- agentruntime.TextDelta{Text: "e2e-hold-started"}:
\t\t\t}
\t\t\tticker := time.NewTicker(50 * time.Millisecond)
\t\t\tdefer ticker.Stop()
\t\t\tfor {
\t\t\t\tif _, err := os.Stat(releasePath); err == nil {
\t\t\t\t\tbreak
\t\t\t\t}
\t\t\t\tselect {
\t\t\t\tcase <-ctx.Done():
\t\t\t\t\treturn
\t\t\t\tcase <-ticker.C:
\t\t\t\t}
\t\t\t}
\t\t\tselect {
\t\t\tcase <-ctx.Done():
\t\t\t\treturn
\t\t\tcase out <- agentruntime.TextDelta{Text: " e2e-hold-released"}:
\t\t\t}
\t\t\tselect {
\t\t\tcase <-ctx.Done():
\t\t\t\treturn
\t\t\tcase out <- agentruntime.Done{}:
\t\t\t}
\t\t\treturn
\t\t}
`;

export function createAppOverlay(repoRoot, runRoot) {
  const fakeRuntime = join(
    repoRoot,
    "internal",
    "pkg",
    "agentruntime",
    "runtimes",
    "fake",
    "runtime.go",
  );
  const source = readFileSync(fakeRuntime, "utf8");
  if (!source.includes(IMPORT_INJECTION_POINT) || !source.includes(FAILURE_INJECTION_POINT)) {
    throw new Error("fake runtime changed: deterministic overlay cannot be applied safely");
  }
  const runtimeOverlay = join(runRoot, "fake-runtime.go");
  writeFileSync(
    runtimeOverlay,
    source
      .replace(IMPORT_INJECTION_POINT, IMPORT_REPLACEMENT)
      .replace(FAILURE_INJECTION_POINT, OVERLAY_BRANCHES + FAILURE_INJECTION_POINT),
    { mode: 0o600 },
  );

  const overlayPath = join(runRoot, "go-overlay.json");
  writeFileSync(
    overlayPath,
    `${JSON.stringify({
      Replace: {
        [fakeRuntime]: runtimeOverlay,
      },
    })}\n`,
    { mode: 0o600 },
  );
  return overlayPath;
}
