import * as React from "react";

import "./surface-harness.css";
import { SurfaceFrame } from "../../frontend/packages/agentre-ui/src/surfaces/surface-frame.tsx";

// Stands in for a bundled engine: proves it executed, then tries the network from in there.
const ENGINE_SOURCE = `
globalThis.engine = async (probe) => {
  let fetchBlocked = false;
  try { await fetch(probe + "/nested-fetch"); } catch { fetchBlocked = true; }
  const externalScriptBlocked = await new Promise((resolve) => {
    const s = document.createElement("script");
    s.onerror = () => resolve(true);
    s.onload = () => resolve(false);
    s.src = probe + "/nested-evil.js";
    document.head.appendChild(s);
    setTimeout(() => resolve(true), 800);
  });
  return { ran: true, fetchBlocked, externalScriptBlocked };
};
`;

// The nested document has the shape a sandboxed diagram engine uses: its own opaque origin and
// nonce-based CSP, with the engine code handed over a MessagePort and loaded from a blob: URL.
const NESTED_DOCUMENT = `<!doctype html><html><head>
<meta http-equiv="Content-Security-Policy" content="default-src 'none'; script-src 'nonce-n1' 'strict-dynamic'"></head>
<body><script nonce="n1">
const channel = new MessageChannel();
channel.port1.onmessage = (event) => {
  const url = URL.createObjectURL(new Blob([event.data.code], { type: "text/javascript" }));
  const script = document.createElement("script");
  script.src = url;
  script.onload = async () => channel.port1.postMessage(await globalThis.engine(event.data.probe));
  script.onerror = () => channel.port1.postMessage({ ran: false });
  document.head.appendChild(script);
};
window.parent.postMessage({ type: "nested-boot" }, "*", [channel.port2]);
</script></body></html>`;

function surfaceScript(probe) {
  // The nested document is itself markup, so keep the parser from closing this script early.
  const literal = (value) => JSON.stringify(value).replaceAll("</", "<\\/");
  return `
<button id="surface-send-btn" type="button">Send twice</button>
<button id="surface-expand-btn" type="button">Expand</button>
<pre id="boot-token"></pre>
<pre id="display-mode">none</pre>
<pre id="surface-replies">{}</pre>
<pre id="nested-result">pending</pre>
<pre id="worker-result">pending</pre>
<pre id="domain-result">pending</pre>
<pre id="image-result">pending</pre>
<div id="filler"></div>
<script>
(() => {
  const probe = ${literal(probe)};
  const show = (id, value) => { document.getElementById(id).textContent = value; };
  show("boot-token", String(Math.random()));
  const replies = {};
  const post = (id, method, params, extra) =>
    window.parent.postMessage({ jsonrpc: "2.0", id, method, params, ...extra }, "*");
  const message = (text) => ({ text, values: { picked: text } });

  window.addEventListener("message", (event) => {
    if (event.source !== window.parent) return;
    const data = event.data;
    if (data.method === "surface/state" && data.params.layout) {
      const { displayMode } = data.params.layout;
      show("display-mode", displayMode);
      document.getElementById("filler").style.height = displayMode === "fullscreen" ? "3000px" : "0";
      return;
    }
    if (data.id === "ready") {
      show("display-mode", data.result.state.layout.displayMode);
      post("asset", "surface/asset", { path: "engine.js" });
      return;
    }
    if (data.id === "asset") {
      runNested(new TextDecoder().decode(data.result.data));
      return;
    }
    if (data.id) {
      replies[data.id] = data.error ? data.error.data.reason : "ok";
      show("surface-replies", JSON.stringify(replies));
      if (["unsolicited", "forged"].includes(data.id) && replies.unsolicited && replies.forged) {
        console.log("sends without a click answered");
      }
    }
  });

  function runNested(code) {
    const iframe = document.createElement("iframe");
    iframe.setAttribute("sandbox", "allow-scripts");
    iframe.srcdoc = ${literal(NESTED_DOCUMENT)};
    window.addEventListener("message", (event) => {
      if (event.source !== iframe.contentWindow || event.data.type !== "nested-boot") return;
      const port = event.ports[0];
      port.onmessage = (reply) => show("nested-result", JSON.stringify(reply.data));
      port.postMessage({ code, probe });
    });
    document.body.appendChild(iframe);

    try {
      const url = URL.createObjectURL(new Blob(["postMessage('ran')"], { type: "text/javascript" }));
      const worker = new Worker(url);
      worker.onmessage = () => show("worker-result", "ran");
      worker.onerror = () => show("worker-result", "blocked");
    } catch {
      show("worker-result", "blocked");
    }
  }

  document.getElementById("surface-send-btn").addEventListener("click", () => {
    post("click-1", "surface/send", message("first"));
    post("click-2", "surface/send", message("second"));
  });
  document.getElementById("surface-expand-btn").addEventListener("click", () => {
    post("expand", "ui/request-display-mode", { mode: "fullscreen" });
  });

  const reach = (url) => fetch(url).then((r) => r.text(), () => "blocked");
  Promise.all([reach("https://declared.example.test/x"), reach("https://other.example.test/x")])
    .then((answers) => show("domain-result", answers.join()));

  const load = (tag, attributes) => new Promise((resolve) => {
    const element = Object.assign(document.createElement(tag), attributes);
    element.onload = () => resolve("loaded");
    element.onerror = () => resolve("blocked");
    document.head.appendChild(element);
  });
  Promise.all([
    load("img", { src: "https://images.example.test/a.svg" }),
    load("script", { src: "https://images.example.test/a.js" }),
    load("link", { rel: "stylesheet", href: "https://images.example.test/a.css" }),
  ]).then((answers) => show("image-result", answers.join()));

  post("ready", "surface/ready", { protocolVersion: 1 });
  // Without a click: a plain send, one claiming it was clicked, and one posted past the relay.
  post("unsolicited", "surface/send", message("unsolicited"));
  post("forged", "surface/send", message("forged"), { userActivated: true });
  window.parent.parent.postMessage(
    { jsonrpc: "2.0", id: "bypass", method: "surface/send", params: message("bypass"), userActivated: true },
    "*",
  );
})();
</script>`;
}

function HostileSurface({ hostileHtml }) {
  const params = new URLSearchParams(window.location.search);
  const probe = params.get("probe");
  const domain = params.get("domain");
  const remoteImages = params.has("remoteImages");
  const [sent, setSent] = React.useState([]);
  const [ready, setReady] = React.useState(false);
  const html = React.useMemo(() => hostileHtml + surfaceScript(probe), [hostileHtml, probe]);

  return (
    <main>
      <div data-testid="host-ready">{ready ? "ready" : "booting"}</div>
      <pre data-testid="host-messages">{JSON.stringify(sent)}</pre>
      {/* Virtual lists position rows with a transform, which would trap a fixed overlay. */}
      <button type="button">Before</button>
      <div data-testid="row" style={{ transform: "translateY(20px)", overflow: "hidden" }}>
        <SurfaceFrame
          html={html}
          title="Hostile surface probe"
          actions={["message", "expand", ...(remoteImages ? ["remote-images"] : [])]}
          domains={domain ? [domain] : []}
          assets={["engine.js"]}
          loadAsset={async () => new TextEncoder().encode(ENGINE_SOURCE).buffer}
          claim={{ placement: "tag", name: "hostile" }}
          content="body"
          complete
          canSend
          labels={{ collapse: "Collapse", sent: "Sent", sendFailed: "Not sent" }}
          onReady={() => setReady(true)}
          onSend={async (request) => {
            setSent((previous) => [...previous, request.text]);
            await new Promise((resolve) => setTimeout(resolve, 200));
          }}
        />
      </div>
      <button type="button">After</button>
    </main>
  );
}

const BLANK_PAGE = `<div style="height:200px"></div>
<script>
window.parent.postMessage(
  { jsonrpc: "2.0", id: "ready", method: "surface/ready", params: { protocolVersion: 1 } },
  "*",
);
</script>`;

// The host switches with a class only and declares no color-scheme, as the real hosts do.
const HOST_BACKGROUND = `html, body { background: rgb(250, 240, 230) }
html.dark, html.dark body { background: rgb(24, 25, 27) }`;

/** A page that paints nothing: whatever shows inside the frame is the host's background. */
function BlankSurface() {
  const [ready, setReady] = React.useState(false);
  return (
    <main style={{ padding: 40 }}>
      <style>{HOST_BACKGROUND}</style>
      <div data-testid="host-ready">{ready ? "ready" : "booting"}</div>
      <SurfaceFrame
        html={BLANK_PAGE}
        title="Blank surface"
        actions={[]}
        claim={{ placement: "tag", name: "blank" }}
        content=""
        complete
        canSend={false}
        labels={{ collapse: "Collapse", sent: "Sent", sendFailed: "Not sent" }}
        onReady={() => setReady(true)}
      />
    </main>
  );
}

export function SurfaceHarness({ hostileHtml }) {
  const { searchParams } = new URL(window.location.href);
  if (searchParams.get("page") !== "blank") return <HostileSurface hostileHtml={hostileHtml} />;
  document.documentElement.classList.toggle("dark", searchParams.get("scheme") === "dark");
  return <BlankSurface />;
}
