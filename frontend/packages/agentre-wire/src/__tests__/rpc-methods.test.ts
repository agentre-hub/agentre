import { describe, expect, it } from "vitest";

import {
  ProtobufRpcCodec,
  rpcMethods,
  encodeRpcMethodRequest,
  decodeRpcMethodResponse,
} from "../index";
import {
  AgentredSelfUpdateRejectReason,
  RpcMethod,
} from "../gen/agentre/wire/wire_pb";

// 线上对话身份是 uuid;这些用例要证的是"同一个值原样往返",取一个可读的固定值。
const CONVERSATION_ID = "00000000-0000-7000-8000-000000000042";

describe("typed protobuf RPC methods", () => {
  it("registers every stable production method ID exactly once", () => {
    // ID 是 proto 枚举里的全局稳定值,不是本表的下标:50–54(转录导入四条 + 活动
    // 汇总)至今只有桌面↔daemon 在走,浏览器侧没有调用方,所以这里是一段连号加上
    // 会话思考力度那条(55)与 agentred 自更新那条(56)。
    //
    // 59–62 是端口转发的**声明族**(列举/新增/启停/删除):控制台的设备卡要列它、
    // 改它,所以浏览器侧有调用方。同族的**流族**(63–65:open/close/ack)
    // 刻意不在这张表里 —— 转发流由服务端那侧的 Go 代理与设备对接,浏览器发出的是
    // 普通 HTTP 请求,它一个字节都不经这条 RPC 通道。
    //
    // 78 是列出会话进程;同族的结束进程(79)浏览器没有调用方。
    expect(
      Object.values(rpcMethods)
        .map((method) => method.id)
        .sort((a, b) => a - b),
    ).toEqual([
      ...Array.from({ length: 49 }, (_, index) => index + 1),
      55,
      56,
      57,
      58,
      59,
      60,
      61,
      62,
      66,
      68,
      69,
      70,
      71,
      72,
      73,
      74,
      75,
      76,
      78,
      80,
      81,
      ...Array.from({ length: 24 }, (_, index) => index + 82),
      107,
      108,
    ]);
  });

  it("Given the 18 plugin and app RPC methods, When encoded and decoded, Then requests and responses round-trip", () => {
    const cases = [
      [
        rpcMethods.pluginSetSecrets,
        {
          subject: { kind: "plugin", id: "plg-1" },
          values: { TOKEN: "s" },
          remove: ["OLD"],
        },
        { secretsSet: ["TOKEN"] },
      ],
      [
        rpcMethods.pluginRetry,
        { pluginSyncId: "plg-1" },
        { plugin: { syncId: "plg-1", state: "ready" } },
      ],
      [rpcMethods.pluginLog, { pluginSyncId: "plg-1" }, { text: "ok\n" }],
      [
        rpcMethods.pluginOAuthStart,
        { pluginSyncId: "plg-1", redirectUri: "http://127.0.0.1/cb" },
        {
          authorizeUrl: "https://auth.example.com",
          state: "st",
          expiresAt: 1000n,
        },
      ],
      [
        rpcMethods.pluginOAuthFinish,
        { pluginSyncId: "plg-1", state: "st", code: "cd", error: "" },
        { plugin: { syncId: "plg-1", state: "ready" } },
      ],
      [
        rpcMethods.pluginBindStart,
        { pluginSyncId: "plg-1" },
        { code: "123456", expiresAt: 2000n },
      ],
      [
        rpcMethods.pluginBindStatus,
        { pluginSyncId: "plg-1", code: "123456", confirm: true, cancel: false },
        { state: "confirmed", externalId: "u1", name: "Alice" },
      ],
      [
        rpcMethods.pluginEvents,
        {
          pluginSyncId: "plg-1",
          events: [
            {
              id: "ev-1",
              kind: "turn.ended",
              at: 3000n,
              json: new Uint8Array([123, 125]),
            },
          ],
        },
        { acceptedIds: ["ev-1"] },
      ],
      [
        rpcMethods.pluginCallTool,
        {
          pluginSyncId: "plg-1",
          tool: "run",
          argumentsJson: new Uint8Array([123, 125]),
          conversationId: CONVERSATION_ID,
          agentSyncId: "ag-1",
        },
        { resultJson: new Uint8Array([123, 125]), isError: false },
      ],
      [
        rpcMethods.pluginCallOpen,
        {
          callId: "c1",
          conversationId: CONVERSATION_ID,
          pluginSyncId: "plg-1",
          tool: "run",
          argumentsJson: new Uint8Array([123, 125]),
          options: { a: "1" },
          origin: {
            case: "surface",
            value: {
              placement: "tag",
              name: "quill",
              contentId: "m-1:0",
              userActivated: true,
            },
          },
        },
        {
          heldOpen: true,
          maxMessageBytes: 262144n,
          windowBytes: 1048576n,
          windowMessages: 16n,
          connectionWindowBytes: 4194304n,
          connectionWindowMessages: 64n,
        },
      ],
      [
        rpcMethods.pluginCatalog,
        { url: "https://example.com/index.json", ref: "main", refresh: true },
        {
          catalogJson: new Uint8Array([123, 125]),
          fetchedAt: 4000n,
          error: "",
        },
      ],
      [
        rpcMethods.appList,
        {},
        { apps: [{ id: "app-1", name: "Status", state: "running" }] },
      ],
      [
        rpcMethods.appInstall,
        {
          source: { type: "directory", path: "/tmp/app" },
          config: { PORT: "8080" },
          secrets: { KEY: "v" },
        },
        { app: { id: "app-1", state: "starting" } },
      ],
      [
        rpcMethods.appControl,
        { appId: "app-1", action: "restart" },
        { app: { id: "app-1", state: "running" } },
      ],
      [
        rpcMethods.appUpdate,
        {
          appId: "app-1",
          autostart: true,
          config: { A: "1" },
          configSet: true,
          access: { enabled: true, agentSyncIds: ["ag-1"] },
        },
        { app: { id: "app-1", autostart: true } },
      ],
      [rpcMethods.appLog, { appId: "app-1" }, { text: "listening\n" }],
      [
        rpcMethods.appOpen,
        { appId: "app-1" },
        { mappingId: 9n, localPort: 8080, path: "/" },
      ],
      [
        rpcMethods.appAgentAnswer,
        { appId: "app-1", allow: true, agentSyncIds: ["ag-1"] },
        { app: { id: "app-1" } },
      ],
      [
        rpcMethods.appSessions,
        { appId: "app-1" },
        {
          sessions: [
            {
              conversationId: "conv-1",
              title: "Daily check",
              agentSyncId: "ag-1",
              agentName: "Ops",
              state: "done",
              createdAt: 1700000000000n,
            },
          ],
        },
      ],
    ] as const;

    for (const [descriptor, req, resp] of cases) {
      const encodedReq = encodeRpcMethodRequest(1n, descriptor, req as never);
      expect(ProtobufRpcCodec.decode(encodedReq).body).toMatchObject({
        case: "typedMethodRequest",
        methodId: descriptor.id,
        method: descriptor.name,
      });
      const encodedResp = ProtobufRpcCodec.encodeTypedMethodResponse(
        1n,
        descriptor,
        resp as never,
      );
      expect(decodeRpcMethodResponse(encodedResp, descriptor)).toMatchObject(
        resp as never,
      );
    }
  });

  it("Given extended ToolApprovalAnswerRequest, RuntimeRunRequest and DeviceFactsResponse fields, When encoded and decoded, Then new fields round-trip", () => {
    const answer = encodeRpcMethodRequest(2n, rpcMethods.toolApprovalAnswer, {
      conversationId: CONVERSATION_ID,
      requestId: "req-1",
      allow: true,
      decision: "session",
      answeredBy: "Telegram · Alice",
    });
    expect(ProtobufRpcCodec.decode(answer).body).toMatchObject({
      case: "typedMethodRequest",
      method: "toolApprovalAnswer",
      value: {
        requestId: "req-1",
        allow: true,
        decision: "session",
        answeredBy: "Telegram · Alice",
      },
    });

    const run = encodeRpcMethodRequest(3n, rpcMethods.runtimeRun, {
      conversationId: CONVERSATION_ID,
      origin: { kind: "plugin", name: "Telegram", person: "Alice" },
    });
    expect(ProtobufRpcCodec.decode(run).body).toMatchObject({
      case: "typedMethodRequest",
      method: "runtimeRun",
      value: {
        origin: { kind: "plugin", name: "Telegram", person: "Alice" },
      },
    });

    const facts = ProtobufRpcCodec.encodeTypedMethodResponse(
      4n,
      rpcMethods.deviceFacts,
      {
        collectedAtMs: 1_800_000_000_000n,
        plugins: [
          {
            syncId: "plg-1",
            key: "github",
            state: "ready",
            secretsSet: ["TOKEN"],
            tools: [{ name: "list_issues", readOnly: true, hidden: false }],
          },
        ],
        apps: [
          {
            id: "status",
            name: "Status",
            kind: "program",
            state: "running",
            usesAgents: true,
            visitorAware: true,
            agentAccess: {
              enabled: true,
              agentSyncIds: ["ag-1"],
              pending: false,
            },
            entry: "/",
            panel: {
              defaultSlot: "rightBottom",
              follow: true,
              permissions: ["clipboard-read"],
            },
            shareable: true,
          },
        ],
      },
    );
    expect(
      decodeRpcMethodResponse(facts, rpcMethods.deviceFacts),
    ).toMatchObject({
      plugins: [{ syncId: "plg-1", key: "github", secretsSet: ["TOKEN"] }],
      apps: [
        {
          id: "status",
          kind: "program",
          state: "running",
          panel: {
            defaultSlot: "rightBottom",
            follow: true,
            permissions: ["clipboard-read"],
          },
          shareable: true,
        },
      ],
    });
  });

  it("Given workspaceFsStat probes candidates, When encoded and decoded, Then root, relPaths, exists, relPath and isDir round-trip", () => {
    expect(rpcMethods.workspaceFsStat.id).toBe(RpcMethod.WORKSPACE_FS_STAT);
    const request = encodeRpcMethodRequest(10n, rpcMethods.workspaceFsStat, {
      root: "/repo",
      relPaths: ["frontend/shots", "shots"],
    });
    expect(ProtobufRpcCodec.decode(request).body).toMatchObject({
      case: "typedMethodRequest",
      methodId: RpcMethod.WORKSPACE_FS_STAT,
      method: "workspaceFsStat",
      value: { root: "/repo", relPaths: ["frontend/shots", "shots"] },
    });
    const response = ProtobufRpcCodec.encodeTypedMethodResponse(
      10n,
      rpcMethods.workspaceFsStat,
      { exists: true, relPath: "shots", isDir: true },
    );
    expect(ProtobufRpcCodec.decode(response).body).toMatchObject({
      case: "typedMethodResponse",
      methodId: RpcMethod.WORKSPACE_FS_STAT,
      method: "workspaceFsStat",
      value: { exists: true, relPath: "shots", isDir: true },
    });
  });

  it("Given review git RPC methods, When encoded and decoded, Then heads/range/fileAt/merge/syncRemote round-trip", () => {
    expect(rpcMethods.workspaceFsGitHeads.id).toBe(
      RpcMethod.WORKSPACE_FS_GIT_HEADS,
    );
    const headsReq = encodeRpcMethodRequest(
      11n,
      rpcMethods.workspaceFsGitHeads,
      { root: "/repo" },
    );
    expect(ProtobufRpcCodec.decode(headsReq).body).toMatchObject({
      case: "typedMethodRequest",
      methodId: RpcMethod.WORKSPACE_FS_GIT_HEADS,
      method: "workspaceFsGitHeads",
      value: { root: "/repo" },
    });
    const headsResp = ProtobufRpcCodec.encodeTypedMethodResponse(
      11n,
      rpcMethods.workspaceFsGitHeads,
      {
        heads: [{ name: "main", sha: "a".repeat(40), current: true }],
        defaultBase: "main",
        originHeads: ["main"],
        originHasDefaultBase: true,
      },
    );
    expect(ProtobufRpcCodec.decode(headsResp).body).toMatchObject({
      case: "typedMethodResponse",
      method: "workspaceFsGitHeads",
      value: { defaultBase: "main", originHasDefaultBase: true },
    });

    expect(rpcMethods.workspaceFsGitRange.id).toBe(
      RpcMethod.WORKSPACE_FS_GIT_RANGE,
    );
    const rangeReq = encodeRpcMethodRequest(
      12n,
      rpcMethods.workspaceFsGitRange,
      {
        root: "/repo",
        base: "main",
        head: "feat/x",
        direct: false,
      },
    );
    expect(ProtobufRpcCodec.decode(rangeReq).body).toMatchObject({
      case: "typedMethodRequest",
      method: "workspaceFsGitRange",
      value: { root: "/repo", base: "main", head: "feat/x", direct: false },
    });

    expect(rpcMethods.workspaceFsGitFileAt.id).toBe(
      RpcMethod.WORKSPACE_FS_GIT_FILE_AT,
    );
    const fileResp = ProtobufRpcCodec.encodeTypedMethodResponse(
      13n,
      rpcMethods.workspaceFsGitFileAt,
      { content: new Uint8Array([104, 105]), exists: true, tooLarge: false },
    );
    expect(ProtobufRpcCodec.decode(fileResp).body).toMatchObject({
      case: "typedMethodResponse",
      method: "workspaceFsGitFileAt",
      value: { exists: true, tooLarge: false },
    });

    expect(rpcMethods.workspaceFsGitMerge.id).toBe(
      RpcMethod.WORKSPACE_FS_GIT_MERGE,
    );
    const mergeReq = encodeRpcMethodRequest(
      14n,
      rpcMethods.workspaceFsGitMerge,
      {
        root: "/repo",
        base: "main",
        source: "feat/x",
        expectedSource: "b".repeat(40),
        method: "squash",
        title: "Merge feat/x",
      },
    );
    expect(ProtobufRpcCodec.decode(mergeReq).body).toMatchObject({
      case: "typedMethodRequest",
      method: "workspaceFsGitMerge",
      value: { base: "main", source: "feat/x", method: "squash" },
    });

    expect(rpcMethods.workspaceFsGitSyncRemote.id).toBe(
      RpcMethod.WORKSPACE_FS_GIT_SYNC_REMOTE,
    );
    const syncReq = encodeRpcMethodRequest(
      15n,
      rpcMethods.workspaceFsGitSyncRemote,
      {
        root: "/repo",
        remoteName: "agentre",
        url: "https://app.agentrehub.com/git/p1.git",
        pushBranch: "feat/x",
      },
    );
    expect(ProtobufRpcCodec.decode(syncReq).body).toMatchObject({
      case: "typedMethodRequest",
      method: "workspaceFsGitSyncRemote",
      value: { remoteName: "agentre", pushBranch: "feat/x" },
    });
  });

  // 规格「设备页」：控制台展开一台设备点「刷新」，经中继叫它立即重探（refresh）并交回新情况。
  it("Given the console refreshes a device, When encoding device.facts, Then refresh and the reported runtimes round-trip", () => {
    expect(rpcMethods.deviceFacts.id).toBe(RpcMethod.DEVICE_FACTS);
    const request = encodeRpcMethodRequest(9n, rpcMethods.deviceFacts, {
      refresh: true,
    });
    expect(ProtobufRpcCodec.decode(request).body).toMatchObject({
      case: "typedMethodRequest",
      methodId: RpcMethod.DEVICE_FACTS,
      method: "deviceFacts",
      value: { refresh: true },
    });
    const response = ProtobufRpcCodec.encodeTypedMethodResponse(
      9n,
      rpcMethods.deviceFacts,
      {
        collectedAtMs: 1_800_000_000_000n,
        runtimes: [{ runtime: "codex", found: true, version: "0.46.0" }],
      },
    );
    expect(
      decodeRpcMethodResponse(response, rpcMethods.deviceFacts),
    ).toMatchObject({
      collectedAtMs: 1_800_000_000_000n,
      runtimes: [{ runtime: "codex", found: true, version: "0.46.0" }],
    });
  });

  it("Given a device query, When encoding CLI models, Then device config and model identities round-trip including an empty catalog", () => {
    expect(rpcMethods.cliModelsList.id).toBe(RpcMethod.CLI_MODELS_LIST);
    const request = encodeRpcMethodRequest(8n, rpcMethods.cliModelsList, {
      backendType: "piagent",
      cliPath: "/device/pi",
      envJson: '{"X":"device"}',
    });
    expect(ProtobufRpcCodec.decode(request).body).toMatchObject({
      case: "typedMethodRequest",
      methodId: RpcMethod.CLI_MODELS_LIST,
      method: "cliModelsList",
      value: {
        backendType: "piagent",
        cliPath: "/device/pi",
        envJson: '{"X":"device"}',
      },
    });
    for (const models of [
      [
        {
          value: "provider/id",
          displayName: "Model",
          modelId: "id",
          group: "provider",
          legacy: true,
        },
      ],
      [],
    ]) {
      const response = ProtobufRpcCodec.encodeTypedMethodResponse(
        8n,
        rpcMethods.cliModelsList,
        {
          models,
          effectiveValue: "provider/id",
          effectiveModelId: "id",
        },
      );
      expect(
        decodeRpcMethodResponse(response, rpcMethods.cliModelsList),
      ).toMatchObject({
        models,
        effectiveValue: "provider/id",
        effectiveModelId: "id",
      });
    }
  });

  it("Given a session CLI choice, When encoding run, switch, reset and summary frames, Then the raw selection survives", () => {
    for (const choice of [
      { mode: "fixed", value: "provider/id" },
      { mode: "cli-default", value: "" },
      { mode: "", value: "" },
    ]) {
      const run = encodeRpcMethodRequest(10n, rpcMethods.runtimeRun, {
        conversationId: CONVERSATION_ID,
        cliModelMode: choice.mode,
        cliModel: choice.value,
      });
      expect(ProtobufRpcCodec.decode(run).body).toMatchObject({
        case: "typedMethodRequest",
        value: { cliModelMode: choice.mode, cliModel: choice.value },
      });
      const setting = encodeRpcMethodRequest(
        11n,
        rpcMethods.setSessionCLIModel,
        {
          conversationId: CONVERSATION_ID,
          ...choice,
        },
      );
      expect(ProtobufRpcCodec.decode(setting).body).toMatchObject({
        case: "typedMethodRequest",
        methodId: RpcMethod.SET_SESSION_CLI_MODEL,
        value: { conversationId: CONVERSATION_ID, ...choice },
      });
      const switchModel = encodeRpcMethodRequest(
        12n,
        rpcMethods.runtimeSetCLIModel,
        {
          conversationId: CONVERSATION_ID,
          value: choice.value,
        },
      );
      expect(ProtobufRpcCodec.decode(switchModel).body).toMatchObject({
        case: "typedMethodRequest",
        methodId: RpcMethod.RUNTIME_SET_CLI_MODEL,
        value: { conversationId: CONVERSATION_ID, value: choice.value },
      });
      const listed = ProtobufRpcCodec.encodeTypedMethodResponse(
        13n,
        rpcMethods.sessionList,
        {
          sessions: [
            {
              conversationId: CONVERSATION_ID,
              cliModelMode: choice.mode,
              cliModel: choice.value,
            },
          ],
        },
      );
      expect(
        decodeRpcMethodResponse(listed, rpcMethods.sessionList).sessions[0],
      ).toMatchObject({
        cliModelMode: choice.mode,
        cliModel: choice.value,
      });
    }
  });

  // 75(toolApproval.answer):控制台按 (对话, requestId) 答任意 toolKey 的工具审批卡。
  it("pairs the tool approval answer descriptor with its generated proto ID", () => {
    expect(rpcMethods.toolApprovalAnswer.id).toBe(
      RpcMethod.TOOL_APPROVAL_ANSWER,
    );
    const encoded = encodeRpcMethodRequest(7n, rpcMethods.toolApprovalAnswer, {
      conversationId: CONVERSATION_ID,
      requestId: "ctl-1",
      allow: true,
    });
    expect(ProtobufRpcCodec.decode(encoded).body).toMatchObject({
      case: "typedMethodRequest",
      methodId: RpcMethod.TOOL_APPROVAL_ANSWER,
      method: "toolApprovalAnswer",
      value: expect.objectContaining({
        conversationId: CONVERSATION_ID,
        requestId: "ctl-1",
        allow: true,
      }),
    });
  });

  // 设备本地后端凭据一族(66、68–72):控制台对绑定设备发这六个操作。67(auth.direct)不在
  // 表里,只有桌面端的 Go 连接池发它。
  it("pairs every backend credential descriptor with its generated proto ID", () => {
    expect(rpcMethods.backendCredentialStatus.id).toBe(
      RpcMethod.BACKEND_CREDENTIAL_STATUS,
    );
    expect(rpcMethods.openClawTokenSet.id).toBe(RpcMethod.OPENCLAW_TOKEN_SET);
    expect(rpcMethods.hermesAuthProviders.id).toBe(
      RpcMethod.HERMES_AUTH_PROVIDERS,
    );
    expect(rpcMethods.hermesLogin.id).toBe(RpcMethod.HERMES_LOGIN);
    expect(rpcMethods.hermesLogout.id).toBe(RpcMethod.HERMES_LOGOUT);
    expect(rpcMethods.backendConnectionTest.id).toBe(
      RpcMethod.BACKEND_CONNECTION_TEST,
    );
  });

  // 测试连接的结构化结果要整格过线:控制台按 code 本地化,按 openclawAgents 给出可选项。
  it("round-trips a backend connection test result", () => {
    const encoded = ProtobufRpcCodec.encodeTypedMethodResponse(
      9n,
      rpcMethods.backendConnectionTest,
      {
        ok: true,
        latencyMs: 42n,
        gatewayVersion: "2026.7.1",
        protocol: 4,
        openclawAgents: [{ id: "main", name: "Main", isDefault: true }],
      },
    );
    const decoded = decodeRpcMethodResponse(
      encoded,
      rpcMethods.backendConnectionTest,
    );
    expect(decoded).toMatchObject({
      ok: true,
      latencyMs: 42n,
      gatewayVersion: "2026.7.1",
      protocol: 4,
    });
    expect(decoded.openclawAgents[0]).toMatchObject({
      id: "main",
      isDefault: true,
    });
  });

  // 端口转发声明族:控制台按 id 停用与删除,按端口 + 名称新增。这张表是手写的,
  // 所以四条都与生成的枚举直接对钉。
  it("pairs every port forward declaration descriptor with its generated proto ID", () => {
    expect(rpcMethods.portForwardList.id).toBe(RpcMethod.PORT_FORWARD_LIST);
    expect(rpcMethods.portForwardCreate.id).toBe(RpcMethod.PORT_FORWARD_CREATE);
    expect(rpcMethods.portForwardSetEnabled.id).toBe(
      RpcMethod.PORT_FORWARD_SET_ENABLED,
    );
    expect(rpcMethods.portForwardDelete.id).toBe(RpcMethod.PORT_FORWARD_DELETE);
  });

  // 一条映射的每一格都要过得了线:控制台拿 enabled 决定出不出「打开」,拿 port
  // 拼访问地址,拿 name 认它是哪个服务。
  it("round-trips a port forward mapping with its enabled bit and timestamps", () => {
    const listed = ProtobufRpcCodec.encodeTypedMethodResponse(
      5n,
      rpcMethods.portForwardList,
      {
        mappings: [
          {
            id: 7n,
            port: 3000,
            name: "dev server",
            // 启用位取 true 而不是 false:proto3 的隐式存在让 false 等同「这一格
            // 没写」,一个把 enabled 整个漏掉、或者映到另一个字段号的编码器,解出来
            // 照样是 false —— 用 false 钉不住这一格。下面那条停用的行补 false 这一
            // 侧(它要证的是「停用的声明整行保留」,不是字段映射对不对)。
            enabled: true,
            createtime: 1757000000n,
            updatetime: 1757000001n,
          },
          { id: 8n, port: 3001, name: "docs", enabled: false },
        ],
      },
    );
    const decoded = decodeRpcMethodResponse(
      listed,
      rpcMethods.portForwardList,
    ).mappings;
    expect(decoded[0]).toMatchObject({
      id: 7n,
      port: 3000,
      name: "dev server",
      enabled: true,
      // 时间戳过线是这条用例名字里就写着的一半,断言得真的问到它们:少了这两句,
      // createtime / updatetime 改字段号或整个掉出 PortForwardMapping 都不会红。
      createtime: 1757000000n,
      updatetime: 1757000001n,
    });
    // 停用是「保留声明、拒绝访问」:那一行整行都要还在。
    expect(decoded[1]).toMatchObject({ id: 8n, port: 3001, enabled: false });

    const encoded = encodeRpcMethodRequest(6n, rpcMethods.portForwardCreate, {
      port: 5173,
      name: "vite",
    });
    expect(ProtobufRpcCodec.decode(encoded).body).toMatchObject({
      case: "typedMethodRequest",
      methodId: RpcMethod.PORT_FORWARD_CREATE,
      method: "portForwardCreate",
      value: expect.objectContaining({ port: 5173, name: "vite" }),
    });
  });
  // 这张表是手写的:id 写错不会被编译器发现,只会在对端解出「未知 method ID」时爆掉。
  // 新加的这条因此与生成的枚举直接对钉。
  it("pairs the session counts descriptor with its generated proto ID", () => {
    expect(rpcMethods.sessionCounts.id).toBe(RpcMethod.SESSION_COUNTS);
  });

  it("pairs the session reasoning effort descriptor with its generated proto ID", () => {
    expect(rpcMethods.setSessionReasoningEffort.id).toBe(
      RpcMethod.SET_SESSION_REASONING_EFFORT,
    );
  });

  // skill 命令清单:浏览器的输入框要靠它补全 —— 它必须落在本表里而不只是 Go 侧的
  // 方法常量,否则浏览器这条路只有类型、没有可发起的调用。
  it("pairs the skill commands descriptor with its generated proto ID", () => {
    expect(rpcMethods.skillCommands.id).toBe(RpcMethod.SKILLS_COMMANDS);
  });

  // agentred 自更新(spec 2026-09-03):浏览器与桌面端都要能发起它,所以它必须落在
  // 本表里而不只是 Go 侧的方法常量。
  it("pairs the agentred self-update descriptor with its generated proto ID", () => {
    expect(rpcMethods.agentredSelfUpdate.id).toBe(
      RpcMethod.AGENTRED_SELF_UPDATE,
    );
  });

  it("encodes runtime.run by stable method ID without exposing payload bytes", () => {
    const payload = encodeRpcMethodRequest(9n, rpcMethods.runtimeRun, {
      conversationId: CONVERSATION_ID,
      userText: "hello",
    });
    expect(ProtobufRpcCodec.decode(payload)).toEqual({
      id: 9n,
      body: {
        case: "typedMethodRequest",
        methodId: 16,
        method: "runtimeRun",
        value: expect.objectContaining({
          conversationId: CONVERSATION_ID,
          userText: "hello",
        }),
      },
    });
  });

  it("round-trips server production method families through typed descriptors", () => {
    const cases = [
      [rpcMethods.sessionPendingWaiters, { conversationId: CONVERSATION_ID }],
      [
        rpcMethods.setModelTarget,
        { conversationId: CONVERSATION_ID, providerKey: "p" },
      ],
      [rpcMethods.runtimeCapabilities, { backendType: "claudecode" }],
      // 会话思考力度:空串是**要写下去的值**(改回跟随后端配置),所以它必须能被
      // 独立编码进请求,而不是靠「省略即不改」。
      [
        rpcMethods.setSessionReasoningEffort,
        { conversationId: CONVERSATION_ID, reasoningEffort: "xhigh" },
      ],
      // 自更新请求带通道与「越过活跃轮次」标志(spec 2026-09-03 决策 8):force 必须
      // 是请求里的显式一位,而不是靠调用方重试来表达。
      [rpcMethods.agentredSelfUpdate, { channel: "stable", force: true }],
      [rpcMethods.skillCatalog, { backendType: "claudecode" }],
      // cwd 必须编得进请求:项目级 skill 只在那个目录下才解析得出来。
      [
        rpcMethods.skillCommands,
        { backendType: "claudecode", cwd: "/srv/project" },
      ],
      [rpcMethods.projectSetLocalPath, { projectSyncId: "p", path: "/tmp" }],
      [rpcMethods.remoteFsListDir, { path: "/tmp" }],
      [rpcMethods.workspaceFsReadFile, { root: "/tmp", relPath: "a.txt" }],
      [rpcMethods.engineDiscover, { providerKey: "p" }],
    ] as const;
    for (const [method, value] of cases) {
      const encoded = encodeRpcMethodRequest(1n, method, value);
      const decoded = ProtobufRpcCodec.decode(encoded);
      expect(decoded.body).toMatchObject({
        case: "typedMethodRequest",
        methodId: method.id,
        method: method.name,
      });
    }
  });

  // 应答只回受理结果、不回升级进度(spec「远程一键升级」),但拒绝原因必须逐条可
  // 判别:界面按原因分支(活跃轮次那条还要显示条数并走二次确认),只回一句人话会
  // 逼消费端去反解文案。
  it("states a machine-discriminable reject reason and the active turn count on a refused self-update", () => {
    const refused = ProtobufRpcCodec.encodeTypedMethodResponse(
      4n,
      rpcMethods.agentredSelfUpdate,
      {
        accepted: false,
        rejectReason: AgentredSelfUpdateRejectReason.ACTIVE_TURNS,
        activeTurns: 2,
        message: "2 turns are still running",
      },
    );
    expect(
      decodeRpcMethodResponse(refused, rpcMethods.agentredSelfUpdate),
    ).toMatchObject({
      accepted: false,
      rejectReason: AgentredSelfUpdateRejectReason.ACTIVE_TURNS,
      activeTurns: 2,
    });
    expect(AgentredSelfUpdateRejectReason.IN_PROGRESS).not.toBe(
      AgentredSelfUpdateRejectReason.ACTIVE_TURNS,
    );
  });

  // 决策 4:daemon 自报的是**版本号**与**短 commit** 两个独立字段,而不是
  // BuildIdentity() 那个「版本 (commit)」展示串 —— 解析展示串等于把展示格式变成
  // 契约。两处应答(桌面端心跳走 health.ping、server 建镜像连接走 auth.account)
  // 报的是同一对取值,所以两处都要有位置放它们。
  it("carries the daemon build version and short commit as two independent fields on both self-reporting responses", () => {
    const ping = ProtobufRpcCodec.encodeTypedMethodResponse(
      1n,
      rpcMethods.healthPing,
      { daemonVersion: "0.4.2", daemonCommit: "a1b2c3d" },
    );
    expect(decodeRpcMethodResponse(ping, rpcMethods.healthPing)).toMatchObject({
      daemonVersion: "0.4.2",
      daemonCommit: "a1b2c3d",
    });

    const account = ProtobufRpcCodec.encodeTypedMethodResponse(
      2n,
      rpcMethods.authAccount,
      { ok: true, daemonVersion: "0.4.2", daemonCommit: "a1b2c3d" },
    );
    expect(
      decodeRpcMethodResponse(account, rpcMethods.authAccount),
    ).toMatchObject({ daemonVersion: "0.4.2", daemonCommit: "a1b2c3d" });
  });

  // 规格「设备页」每行显示系统：未登录账号时已配对 agentred 的系统只能从心跳里来，写法与
  // 桌面端报给 server 的 platform 一致（GOOS/GOARCH）。
  it("carries the daemon's OS as GOOS/GOARCH on the heartbeat", () => {
    const ping = ProtobufRpcCodec.encodeTypedMethodResponse(
      4n,
      rpcMethods.healthPing,
      { os: "linux/amd64" },
    );
    expect(decodeRpcMethodResponse(ping, rpcMethods.healthPing)).toMatchObject({
      os: "linux/amd64",
    });
  });

  // 决策 5 的协议前提:未注入 commit 的本地构建照报版本号(它自称 1.0.0),短 commit
  // 是空串。两者必须能被分别表达,否则「开发构建永不劝升」在协议层就无从判定。
  it("lets a build without an injected commit report a version alongside an empty short commit", () => {
    const ping = ProtobufRpcCodec.encodeTypedMethodResponse(
      3n,
      rpcMethods.healthPing,
      { daemonVersion: "1.0.0", daemonCommit: "" },
    );
    expect(decodeRpcMethodResponse(ping, rpcMethods.healthPing)).toMatchObject({
      daemonVersion: "1.0.0",
      daemonCommit: "",
    });
  });

  it("decodes only the response schema paired with the requested method", () => {
    const encoded = ProtobufRpcCodec.encodeTypedMethodResponse(
      3n,
      rpcMethods.remoteFsMkdir,
      { path: "/tmp/new" },
    );
    expect(
      decodeRpcMethodResponse(encoded, rpcMethods.remoteFsMkdir),
    ).toMatchObject({
      path: "/tmp/new",
    });
    expect(() =>
      decodeRpcMethodResponse(encoded, rpcMethods.engineDiscover),
    ).toThrow(/method ID/);
  });
});
