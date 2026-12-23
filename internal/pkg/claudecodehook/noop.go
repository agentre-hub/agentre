package claudecodehook

import "io"

// EmitNoop writes the minimal valid hook output. Lets the claude CLI continue
// without interference.
func EmitNoop(event string, out io.Writer) {
	switch event {
	case "post-tool":
		_, _ = io.WriteString(out, postToolNoop)
	default:
		_, _ = out.Write([]byte("{}\n"))
	}
}
