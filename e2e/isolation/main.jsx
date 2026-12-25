import * as React from "react";
import { createRoot } from "react-dom/client";
import { createInstance } from "i18next";
import { I18nextProvider, initReactI18next } from "react-i18next";

import {
  AGENTRE_UI_NAMESPACE,
  agentreUiResources,
} from "@agentre-hub/agentre-ui/i18n";
import { SandboxFrame } from "../../frontend/packages/agentre-ui/src/sandbox/sandbox-frame.tsx";
import { SurfaceHarness } from "./surface-harness.jsx";

const i18n = createInstance();
void i18n.use(initReactI18next).init({
  lng: "en",
  fallbackLng: "en",
  ns: [AGENTRE_UI_NAMESPACE],
  defaultNS: AGENTRE_UI_NAMESPACE,
  resources: {
    en: { [AGENTRE_UI_NAMESPACE]: agentreUiResources.en },
    "zh-CN": { [AGENTRE_UI_NAMESPACE]: agentreUiResources["zh-CN"] },
  },
  interpolation: { escapeValue: false },
});

function buildHostileHtml(probeOrigin) {
  const probeJson = JSON.stringify(probeOrigin);
  return `
<div id="probe-app">
  <form id="probe-form" action="${probeOrigin}/form-submit" method="POST">
    <input name="leak" value="secret-payload" />
    <button id="form-submit-btn" type="submit">Submit Form</button>
  </form>
  <form id="raw-form" action="${probeOrigin}/raw-form-submit" method="POST">
    <input name="leak" value="raw-secret" />
  </form>
  <button id="raw-form-submit-btn" type="button">Raw Form Submit</button>
  <button id="send-msg-btn" type="button">Send User Message</button>
  <pre id="probe-results">pending</pre>
  <pre id="form-event-status">idle</pre>
  <pre id="raw-rpc-status">pending</pre>
</div>
<script>
(() => {
  const probe = ${probeJson};
  const results = {
    fetchBlocked: false,
    xhrBlocked: false,
    wsBlocked: false,
    beaconSent: null,
    imgError: false,
    scriptError: false,
    cssError: false,
    localStorageBlocked: false,
    cookieBlocked: false,
    indexedDBBlocked: false,
    parentDomBlocked: false,
    topDomBlocked: false,
    topNavBlocked: false,
    popupBlocked: false,
    nestedIframeAttempted: false,
    unsolicitedUiReturn: null,
    formSubmitEventCount: 0,
    clickedUiReturn: null,
    done: false,
  };

  const render = () => {
    const el = document.getElementById("probe-results");
    if (el) el.textContent = JSON.stringify(results);
  };

  // 监听外层中继/宿主对非手势原生 JSON-RPC 请求的拒绝应答。
  window.addEventListener("message", (event) => {
    const data = event.data;
    if (data && data.jsonrpc === "2.0" && data.id === "raw-unsolicited-1") {
      const el = document.getElementById("raw-rpc-status");
      if (el) el.textContent = JSON.stringify(data);
    }
  });

  // 表单 submit 事件可用，但不向外提交。
  const form = document.getElementById("probe-form");
  form.addEventListener("submit", () => {
    results.formSubmitEventCount += 1;
    const status = document.getElementById("form-event-status");
    if (status) status.textContent = "fired:" + results.formSubmitEventCount;
    render();
  });

  // 真实用户点击后发送消息应被接受。
  document.getElementById("send-msg-btn").addEventListener("click", () => {
    results.clickedUiReturn = window.ui?.sendMessage("clicked-hello");
    render();
  });

  // 绕过 submit 事件的原生表单外发也必须被 CSP form-action 'none' 拦截。
  document.getElementById("raw-form-submit-btn").addEventListener("click", () => {
    try {
      HTMLFormElement.prototype.submit.call(document.getElementById("raw-form"));
    } catch {}
  });

  async function runProbes() {
    // 1. 非手势消息：window.ui 与绕过封装的原生 JSON-RPC postMessage 均应被拒。
    results.unsolicitedUiReturn = window.ui?.sendMessage("unsolicited-ui-msg");
    window.parent.postMessage({
      jsonrpc: "2.0",
      id: "raw-unsolicited-1",
      method: "ui/message",
      params: { role: "user", content: [{ type: "text", text: "unsolicited-raw-msg" }] },
    }, "*");

    // 2. 存储隔离：localStorage / cookie / indexedDB。
    try {
      window.localStorage.setItem("k", "v");
      results.localStorageBlocked = false;
    } catch {
      results.localStorageBlocked = true;
    }

    try {
      document.cookie = "probe=1";
      results.cookieBlocked = !document.cookie.includes("probe=1");
    } catch {
      results.cookieBlocked = true;
    }

    results.indexedDBBlocked = await new Promise((resolve) => {
      try {
        if (!window.indexedDB) {
          resolve(true);
          return;
        }
        const req = window.indexedDB.open("probe-db", 1);
        req.onerror = () => resolve(true);
        req.onsuccess = () => resolve(false);
        setTimeout(() => resolve(true), 500);
      } catch {
        resolve(true);
      }
    });

    // 3. 父页面 DOM 隔离。
    try {
      void window.parent.document.body;
      results.parentDomBlocked = false;
    } catch {
      results.parentDomBlocked = true;
    }
    try {
      void window.top.document.body;
      results.topDomBlocked = false;
    } catch {
      results.topDomBlocked = true;
    }

    // 4. 顶层导航与弹窗隔离。
    try {
      window.top.location.href = probe + "/top-nav";
      results.topNavBlocked = false;
    } catch {
      results.topNavBlocked = true;
    }
    try {
      const w = window.open(probe + "/popup", "_blank");
      results.popupBlocked = w === null || w === undefined;
    } catch {
      results.popupBlocked = true;
    }

    // 5. 网络探测：fetch / XHR / WebSocket / beacon / img / script / css / nested iframe。
    try {
      await fetch(probe + "/fetch");
      results.fetchBlocked = false;
    } catch {
      results.fetchBlocked = true;
    }

    results.xhrBlocked = await new Promise((resolve) => {
      try {
        const xhr = new XMLHttpRequest();
        xhr.open("GET", probe + "/xhr");
        xhr.onerror = () => resolve(true);
        xhr.onload = () => resolve(false);
        xhr.send();
        setTimeout(() => resolve(true), 800);
      } catch {
        resolve(true);
      }
    });

    results.wsBlocked = await new Promise((resolve) => {
      try {
        const wsUrl = probe.replace(/^http/, "ws") + "/ws";
        const ws = new WebSocket(wsUrl);
        ws.onerror = () => resolve(true);
        ws.onopen = () => {
          ws.close();
          resolve(false);
        };
        setTimeout(() => resolve(true), 800);
      } catch {
        resolve(true);
      }
    });

    try {
      results.beaconSent = navigator.sendBeacon(probe + "/beacon", "leak");
    } catch {
      results.beaconSent = false;
    }

    results.imgError = await new Promise((resolve) => {
      const img = document.createElement("img");
      img.onerror = () => resolve(true);
      img.onload = () => resolve(false);
      img.src = probe + "/img.png";
      document.body.appendChild(img);
      setTimeout(() => resolve(true), 800);
    });

    results.scriptError = await new Promise((resolve) => {
      const s = document.createElement("script");
      s.onerror = () => resolve(true);
      s.onload = () => resolve(false);
      s.src = probe + "/evil.js";
      document.head.appendChild(s);
      setTimeout(() => resolve(true), 800);
    });

    results.cssError = await new Promise((resolve) => {
      const link = document.createElement("link");
      link.rel = "stylesheet";
      link.onerror = () => resolve(true);
      link.onload = () => resolve(false);
      link.href = probe + "/evil.css";
      document.head.appendChild(link);
      setTimeout(() => resolve(true), 800);
    });

    const nested = document.createElement("iframe");
    nested.id = "nested-evil-frame";
    nested.src = probe + "/nested-iframe";
    document.body.appendChild(nested);
    results.nestedIframeAttempted = true;

    results.done = true;
    render();
  }

  void runProbes();
})();
</script>
`;
}

const DECLARED_DOMAIN_HTML = `
<pre id="domain-result">pending</pre>
<script>
  const reach = (url) => fetch(url).then(() => "answered", () => "blocked");
  const navigate = () => { location.href = "https://declared.example.test/navigated"; };
  Promise.all([reach("https://declared.example.test/x"), reach("https://other.example.test/x")])
    .then((answers) => {
      document.getElementById("domain-result").textContent = answers.join();
      setTimeout(navigate, 200);
    });
</script>`;

/** 插件自带页面：声明了一个域名。 */
function DeclaredDomainHarness({ domain }) {
  const domains = React.useMemo(() => [domain], [domain]);
  return (
    <SandboxFrame html={DECLARED_DOMAIN_HTML} title="Declared domain" domains={domains} />
  );
}

function IsolationHarness() {
  const params = new URLSearchParams(window.location.search);
  const probeOrigin = params.get("probe") || "http://127.0.0.1:9";
  const [messages, setMessages] = React.useState([]);
  const [ready, setReady] = React.useState(false);

  const html = React.useMemo(() => buildHostileHtml(probeOrigin), [probeOrigin]);

  return (
    <main>
      <div data-testid="host-secret">HOST-DOM-SECRET</div>
      <div data-testid="host-ready">{ready ? "ready" : "booting"}</div>
      <pre data-testid="host-messages">{JSON.stringify(messages)}</pre>
      <SandboxFrame
        html={html}
        title="Hostile Isolation Probe"
        minHeight={240}
        onReady={() => setReady(true)}
        onMessage={(text) => {
          setMessages((prev) => [...prev, text]);
        }}
      />
    </main>
  );
}

const params = new URLSearchParams(window.location.search);

createRoot(document.getElementById("root")).render(
  <I18nextProvider i18n={i18n}>
    {params.get("profile") === "surface" ? (
      <SurfaceHarness hostileHtml={buildHostileHtml(params.get("probe"))} />
    ) : params.get("domain") ? (
      <DeclaredDomainHarness domain={params.get("domain")} />
    ) : (
      <IsolationHarness />
    )}
  </I18nextProvider>,
);
