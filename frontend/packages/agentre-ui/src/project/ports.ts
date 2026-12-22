/**
 * 项目这一面的宿主边界（规格 2026-08-22，决策 7）。
 *
 * 两端的数据形状根本不同：桌面端是数字 `id` 经 wailsjs，`agentre-server` 是字符串
 * `syncId` 经 REST。所以包里不认识任何一端的后端，只认这里这几个 view 与 port —— 与
 * `engine/ports.ts` 同一条路子，那一组已经带着引擎面板跨两端服役。
 *
 * **能力差异用可选 port 表达，不用 `isDesktop` 分支**：没有那个 port 就没有那个入口。
 */

/** 选择器左栏里的一台机器。`id` 在服务端是指纹、在桌面端是 deviceID，包不关心。 */
export interface PickerMachine {
  id: string;
  name: string;
  /** 只影响图标与文案，不影响能不能选。 */
  kind: "agentred" | "desktop";
  online: boolean;
  /** 同名设备靠它再分一次；宿主给不出时不加这一截。 */
  fingerprint?: string;
}

/** 目录里的一条。`size` / `mtime` 本轮没有呈现件用得上，故不进这个契约。 */
export interface DirectoryEntry {
  name: string;
  isDir: boolean;
  /** 符号链接：挂一枚角标，不改变能不能选。 */
  symlink?: boolean;
}

export interface ListDirResult {
  /** 那台机器解析后的**绝对路径**：请求里传空串就是它的 $HOME，以返回的为准。 */
  path: string;
  entries: DirectoryEntry[];
  /** 条目过多时为 true —— 只列出了前若干项，**不能假装这就是全部**。 */
  truncated: boolean;
  /**
   * **当前这个目录**是不是 git 仓库。
   *
   * 是当前目录、不是每个子目录：判据是这次列出来的条目里有没有 `.git`，而子目录里
   * 有什么，这一次请求根本没读。曾经把它画成逐行角标——那是画了一个后端答不出来的东西。
   */
  isGitRepo?: boolean;
}

/**
 * 一次失败落在哪一类。
 *
 * 分得开是有代价才做的：「空目录」与「不让看」在界面上必须是两件不同的事——把权限
 * 拒绝画成一个空目录，用户会以为那台机器上什么都没有。
 */
export type DirectoryFailureKind =
  | "denied"
  | "notFound"
  | "notDir"
  | "refused"
  | "exists"
  | "invalidName"
  | "disconnected"
  | "unknown";

export interface DirectoryFailure {
  kind: DirectoryFailureKind;
  /** 宿主给的原文，只在 `unknown` 那一档兜底显示。 */
  message: string;
}

/**
 * port **交出判别式结果，而不是抛错**。
 *
 * 错误分类是 wire 相关的：`agentre-server` 读的是稳定 RPC 错误码，
 * 桌面端读的是 wails 那侧的 Go 错误串。让宿主分好类再交进来，包就不必去猜一个它读不懂
 * 的 error 属于哪一档 —— 猜错的代价正是上面那句「把权限拒绝画成空目录」。
 */
export type FsOutcome<T> =
  | { ok: true; result: T }
  | { ok: false; failure: DirectoryFailure };

export type ListDirOutcome = FsOutcome<ListDirResult>;
export type MkdirOutcome = FsOutcome<void>;

export interface ProjectFsPort {
  /**
   * 读一个目录。`path` 传空串 = 那台机器的 $HOME。
   *
   * 连接还没就绪时**让 promise 挂着**，不要立刻回一个 `disconnected` —— 界面靠
   * 「请求在飞」画加载态，回一个失败就变成每次打开都先说一句「连接断了」。
   */
  listDir(machineId: string, path: string): Promise<ListDirOutcome>;
  mkdir(machineId: string, parent: string, name: string): Promise<MkdirOutcome>;
}

/** `parent` 下的 `name` 拼成绝对路径。根目录不重复斜杠。 */
export function joinPath(parent: string, name: string): string {
  if (!parent || parent === "/") return `/${name}`;
  return `${parent.replace(/\/+$/, "")}/${name}`;
}

/** 面包屑：从根一路到当前目录，每一节带它自己的绝对路径。 */
export function breadcrumbOf(path: string): { name: string; path: string }[] {
  const crumbs = [{ name: "/", path: "/" }];
  let walked = "";
  for (const part of path.split("/").filter(Boolean)) {
    walked = `${walked}/${part}`;
    crumbs.push({ name: part, path: walked });
  }
  return crumbs;
}

/**
 * 目录名当场就判得出来的那几种不合法：含斜杠、首尾有空白、`.` 或 `..`、过长。
 *
 * 判在这里而不是等那台机器回一个错：这几种在任何一端都建不出来，白跑一趟往返只是
 * 让用户多等一秒再看到同一句话。真正要机器才知道的（重名、权限）仍然由 port 回。
 */
const INVALID_FOLDER_NAME = /[/]|^\s|\s$|^\.\.?$/;
const MAX_FOLDER_NAME = 255;

export function isValidFolderName(name: string): boolean {
  return (
    name.length > 0 &&
    name.length <= MAX_FOLDER_NAME &&
    !INVALID_FOLDER_NAME.test(name)
  );
}

/**
 * 目录在前、同类按名字排，数字按人读的顺序（`item2` 在 `item10` 前面）。
 *
 * 后端返回什么顺序不该漏到界面上——桌面端本来就在排，合并时不能把它丢掉。
 */
export function sortEntries(entries: DirectoryEntry[]): DirectoryEntry[] {
  return [...entries].sort((a, b) => {
    if (a.isDir !== b.isDir) return a.isDir ? -1 : 1;
    return a.name.localeCompare(b.name, undefined, { numeric: true });
  });
}

// ─── 项目设置这一面 ───────────────────────────────────────────────────────────

/**
 * 一次写失败落在哪一类。
 *
 * 只有中继写（喊某台机器自己写它的路径）真正分得出类；其余的写（改字段、增删成员）
 * 由服务端给一句自带文案的业务码，宿主抽出来原样交进 `message`，分类交 `unknown`。
 */
export type ProjectWriteFailureKind =
  | "notSynced"
  | "pathNotFound"
  | "invalidPath"
  | "disconnected"
  | "unknown";

export interface ProjectWriteFailure {
  kind: ProjectWriteFailureKind;
  /**
   * 宿主已经抽好的业务文案。
   *
   * **只在 `unknown` 那一档显示**：分得出类时包有自己写好的那一句，而宿主手里那串
   * （Go 的 relay 错误文本、HTTP 状态行）对用户没用。分不出类时反过来 —— 服务端的
   * 业务码自带一句人话（「该 Agent 已经是这个项目的成员」），吞掉它折成「保存失败」
   * 等于让人对着一个按了没反应的按钮猜。
   */
  message?: string;
}

export type ProjectWriteOutcome =
  | { ok: true }
  | { ok: false; failure: ProjectWriteFailure };

/** 这个项目在某台机器上的那一行。 */
export interface ProjectMachineView {
  id: string;
  name: string;
  kind: "agentred" | "desktop";
  online: boolean;
  /** 空串 = 还没配。 */
  path: string;
  /**
   * 宿主自己就是这台机器（桌面端的本机）：带「本机」角标，且挑目录走原生对话框。
   * web 宿主没有这样一行。
   */
  isSelf?: boolean;
  /**
   * 改这一行的路径，要不要那台机器在线。
   *
   * **由「写往哪去」决定，不由机器类型决定** —— 经中继喊那台机器自己写才要它在线
   * （agentre-server 上别人的桌面端：路径只住在它的上报组，服务端写一行下次上报就
   * 被冲掉）；宿主自己写得了的都不要（本机、账号级同步对象、桌面端本地那张位置表）。
   *
   * 这是一件 wire 事实，只有宿主知道，所以由宿主说出来；包只负责「要在线而它不在线
   * 时这一行怎么表现」。**与「能不能浏览目录」是两件事**：浏览一律要那台机器在线
   * （离线的机器答不出目录里有什么），此前两者被同一个 disabled 绑在了一起，于是
   * 离线的 agentred 明明配得了路径却连输入框都是灰的。
   */
  writeNeedsOnline?: boolean;
  /**
   * 这一行有没有可移除的东西。两类机器问的不是同一件事：agentred 问「同步组里有没有
   * 那一行」，桌面端问「那台机器上配了没有」—— 由宿主判，包不认识任何一端的存储。
   */
  removable: boolean;
  /**
   * 这台机器上有这个项目的成员。
   *
   * 「机器与路径」那一节回答的是**「这个项目在哪」**，不是「账号里有哪些机器」——
   * 所以默认只列 `isSelf || path || hasMember` 这三类，其余收进「＋ 在别的机器上配
   * 路径」。此前那一节把账号里的每一台 agentred 都摊开：配了八台，一个刚建的项目
   * 就画九行、其中八行是空的。
   *
   * **可选即能力**：宿主答不出「某个成员的 Agent 绑在哪台机器上」时不给它，那一节
   * 退成「本机 + 已配路径的」，功能不减，只是少一档自动带出来的行。清单本身仍然是
   * 全的（`listMachines` 照旧返回账号里的每一台），要不要直接列出来才是这一格决定的
   * —— 包拿得到全集，才画得出那颗「＋」里能挑什么。
   */
  hasMember?: boolean;
  /**
   * 这台是项目默认设备（规格 2026-11-25「项目」）：新会话派发时排在账号设备顺序之前。
   * 宿主挂了 `setDefaultMachine` 才有意义。
   */
  isDefault?: boolean;
  /**
   * 这台机器的设备指纹。宿主给了，`focusDevice`（「添加路径」直落到这台设备）才对得上
   * 它；行 id 在两端不同源（桌面端是配对表数字 id / 本机哨兵，server 是指纹），所以
   * 不拿 id 当指纹用。
   */
  fingerprint?: string;
}

export interface ProjectMemberView {
  /** 宿主用来定位这条成员关系的键（本仓是 member syncId，桌面端是 agentID）。 */
  id: string;
  name: string;
  /** 颜色 token，画身份方块用。 */
  color?: string;
  /** 图标或预设的持久化 key。 */
  avatarIconKey?: string;
  avatarDataUrl?: string;
  /** 继承自祖先项目：能用，但**不在这个项目里**，所以这里移除不了它。 */
  inherited?: boolean;
  /** 继承来源的项目名。 */
  inheritedFrom?: string;
}

export interface ProjectCandidateView {
  id: string;
  name: string;
  color?: string;
  /** 图标或预设的持久化 key。 */
  avatarIconKey?: string;
  avatarDataUrl?: string;
  /**
   * 加不了。**留在列表里并说出原因**，不是静默消失 —— 一个用户以为自己有的 Agent
   * 凭空不见，比一行灰字更让人找不着北。
   */
  disabled?: boolean;
  disabledReason?: string;
}

export interface ProjectSettingsView {
  id: string;
  name: string;
  description: string;
  /** 图标 key。解成图标是宿主的事（见 `ProjectSettingsDialogProps.iconField`）。 */
  icon?: string;
  /** 颜色 token，如 "agent-3"。 */
  color?: string;
  /** 空串 = 挂在根上。 */
  parentId: string;
  members: ProjectMemberView[];
  /** 还不是成员、可以加进来的。 */
  candidates: ProjectCandidateView[];
}

/** 一次改字段要写哪几格。只递改动的那几格 —— 值没变的不发。 */
export interface ProjectFieldValues {
  name?: string;
  description?: string;
  icon?: string;
  color?: string;
  parentId?: string;
}

export interface ProjectSettingsPorts {
  updateFields(
    projectId: string,
    fields: ProjectFieldValues,
  ): Promise<ProjectWriteOutcome>;
  addMember(
    projectId: string,
    candidateId: string,
  ): Promise<ProjectWriteOutcome>;
  /**
   * 递整条成员 view 而不是一个 id：两端拿来定位的键不是同一个东西（本仓删的是成员
   * 关系那条记录，桌面端删的是「项目 × Agent」这一对），递整条让宿主自己挑。
   */
  removeMember(
    projectId: string,
    member: ProjectMemberView,
  ): Promise<ProjectWriteOutcome>;
  /**
   * 读这个项目的机器清单。
   *
   * 这一个**允许 reject**（与 `ProjectFsPort` 那几个不同）：那边要分类，这边不用——
   * 界面只问「读上来了没有」，没有第二种失败要分辨。包会 catch 并落到 failed 那一档。
   */
  listMachines(projectId: string): Promise<ProjectMachineView[]>;
  /**
   * 写某台机器上的路径。**写往哪去只由那台机器是哪一类决定**，由宿主判：
   * agentred 的路径是账号级同步对象（服务端直写，离线也配得了），桌面端的只住在它
   * 自己的上报组（经中继喊它自己写，因此它必须在线）。
   */
  setMachinePath(
    projectId: string,
    machine: ProjectMachineView,
    path: string,
  ): Promise<ProjectWriteOutcome>;
  clearMachinePath(
    projectId: string,
    machine: ProjectMachineView,
  ): Promise<ProjectWriteOutcome>;
  /**
   * 设项目默认设备；`null` = 取消。只有有路径的设备能设（宿主那一侧也会拒）；移除默认
   * 设备的路径时宿主一并清掉默认。缺席 = 这一端没有默认设备的概念，不画那颗按钮。
   */
  setDefaultMachine?(
    projectId: string,
    machine: ProjectMachineView | null,
  ): Promise<ProjectWriteOutcome>;
  /** 挑目录用的传输，递给包里的目录选择器。 */
  fs: ProjectFsPort;
  /**
   * 宿主自己那台机器的**原生**目录对话框（桌面端挂，web 不挂）。
   *
   * 本机目录用系统原生对话框比任何自绘面板都好，没有理由为了截图上看起来一样而
   * 把它换掉（决策 11）。返回 null = 用户取消了。
   */
  pickLocalDirectory?(): Promise<string | null>;
  /**
   * 「Agentre 托管」那一节（规格 2026-12-10「Git 托管」）。挂了才画，没挂整节不出现
   * —— 与「本机路径」那格同一条：没有那个能力就不摆一个按了没反应的入口。
   */
  hosting?: ProjectHostingPort;
}

// ─── Agentre 托管 ───────────────────────────────────────────────────────────

/** 一次上游同步的结果；`at` 是毫秒时间戳（与看板的 `updatedAt` 同一个单位）。 */
export interface ProjectHostingSync {
  at: number;
  ok: boolean;
  /** 失败归到哪一类，由包翻译成一句话；认不出的码只说失败。 */
  code?: ProjectHostingSyncFailure | (string & {});
  /** server 记下的原文，只进默认收起的详情。 */
  reason?: string;
}

export type ProjectHostingSyncFailure =
  | "diverged"
  | "auth_failed"
  | "network"
  | "rejected"
  | "quota_exceeded"
  | "private_address"
  | "base_missing";

/**
 * `agentre` remote 在一台机器上的处境：已配好 / 同名但地址不同 / 还没配上。
 *
 * 冲突单独一档，因为这一档**只能由人来决定**：项目目录里那个同名 remote 指向别处，
 * 覆盖它就是改别人的仓库配置，所以设置里只说「remote 名冲突」，不自动改。
 */
export type ProjectHostingRemote = "ok" | "conflict" | "missing";

export interface ProjectHostingMachineView {
  /** 宿主用来定位这台机器的键（指纹 / id，两端不同源）。 */
  id: string;
  name: string;
  online?: boolean;
  remote?: ProjectHostingRemote;
  /** 冲突时那个同名 remote 现在指向哪里。 */
  remoteUrl?: string;
}

/** 存储用量与账号配额（同一单位：字节）。 */
export interface ProjectHostingUsageView {
  bytes: number;
  quotaBytes: number;
}

/** 初始基线分支推送失败的原因码（由共享包按语言翻译，detail 作原样可选中文本展示）。 */
export type ProjectHostingBasePushProblemCode =
  | "no_machine"
  | "no_commits"
  | "not_a_repo"
  | "conflict"
  | "auth_failed"
  | "network"
  | "credential_failed"
  | "push_failed"
  | "inspect_failed";

export interface ProjectHostingBasePushProblem {
  machine: string;
  code: ProjectHostingBasePushProblemCode;
  detail?: string;
}

/** 仓库已启用、无上游且仍为空时出现，引导补推基线分支。 */
export interface ProjectHostingBasePush {
  problems?: ProjectHostingBasePushProblem[];
}

/**
 * 托管的三档状态。**没登录是一档，不是「没启用」** —— 前者说明白就能做的一件事（去登录），
 * 后者才该摆「启用」。
 */
export type ProjectHostingView =
  | { state: "signedOut" }
  | {
      state: "disabled";
      repoUrl: string;
      /** 停用前保存的上游地址：重新启用时原样带回，不丢配置。 */
      upstreamUrl?: string;
      tokenSet?: boolean;
      /** 停用只停同步、不删仓库：仓库还在时可以单独确认删除。 */
      repoExists?: boolean;
    }
  | {
      state: "enabled";
      repoUrl: string;
      upstreamUrl: string;
      /** 令牌**只写不读**：这里只有「有没有」，没有值，也永远不会有。 */
      tokenSet: boolean;
      lastSync?: ProjectHostingSync;
      usage?: ProjectHostingUsageView;
      machines?: ProjectHostingMachineView[];
      /** 无上游且仓库仍为空时出现；推送成功后消失。 */
      basePush?: ProjectHostingBasePush;
    };

/**
 * 一次写要干什么。分动作而不是递一个 patch：`sync` / `disable` / `deleteRepo` 三个
 * 根本不是一个字段的修改，折成 patch 只会让宿主去猜「同时给了 enabled=false 和
 * deleteRepo=true 是什么意思」。
 */
export type ProjectHostingAction =
  | { kind: "enable"; upstreamUrl: string; token?: string }
  | { kind: "pushBase" }
  | { kind: "updateUpstream"; upstreamUrl: string; token?: string }
  | { kind: "clearToken" }
  | { kind: "sync" }
  | { kind: "disable" }
  | { kind: "deleteRepo" };

/**
 * 写的结果：成功带一份新视图。失败时 `message` 是能直接给用户看的本地化事实（业务码自带的
 * 那句），没有就给空串，由包说「哪件事没成」；`detail` 是机器原文，进默认收起的详情。
 */
export type ProjectHostingOutcome =
  | { ok: true; view: ProjectHostingView }
  | { ok: false; message: string; detail?: string };

export interface ProjectHostingPort {
  load(projectId: string): Promise<ProjectHostingView>;
  /**
   * 这一端只能看（agentre-server 控制台）：状态与地址之外什么都不画，也不调 `write`。
   */
  readonly?: boolean;
  /**
   * 写。只读端不实现 —— `readonly` 为 true 时包里一次都不会调它。
   */
  write?(
    projectId: string,
    action: ProjectHostingAction,
  ): Promise<ProjectHostingOutcome>;
  /**
   * 走宿主自己的登录流程；登录成了给 true（本节随后重读状态），放弃给 false。
   * 不提供时「需要登录」旁边没有按钮。
   */
  signIn?(): Promise<boolean>;
}

// ─── 新建 / 删除 ─────────────────────────────────────────────────────────────

/** 一次新建要送下去的东西。**只出现真的填了的键**，没填的不翻成空串。 */
export interface ProjectCreateDraft {
  name: string;
  description?: string;
  icon?: string;
  color?: string;
  parentId?: string;
  /** 宿主挂了挑本机目录的能力才可能有它。 */
  localPath?: string;
}

export type ProjectCreateOutcome =
  | { ok: true; id: string }
  | { ok: false; failure: ProjectWriteFailure };

/** 本机 git 探测的结果。`isGitRepo` 为 false 时后两格无意义。 */
export interface ProjectGitInfo {
  isGitRepo: boolean;
  branch?: string;
  origin?: string;
}

/**
 * 建项目的同时，在账号里某台机器上配一条路径（web 宿主挂，桌面端不挂 —— 它有
 * 「本机上的路径」那一格）。
 *
 * **路径进不了建项目那次写**：它不是项目自己的字段，按「项目 × 机器」另存一处
 * （服务端 `CreateProjectRequest` 的注释：「这里没有 path，也不会有」）。所以这里是
 * `create` **之后**紧跟的第二次写，两次之间那个「项目已经建出来了」的中间态由弹窗
 * 当场交代，不靠组头那枚角标兜底 —— 用户刚做完的选择不该静默丢掉。
 */
export interface ProjectCreateMachinesPort {
  /**
   * 账号里可以挑的机器。
   *
   * 回空数组 = 没得挑，那一格整格不出现：一个点开是空的入口比没有更糟。与
   * `ProjectSettingsPorts.listMachines` 不同，这时**还没有项目**，所以不带 projectId。
   * 允许 reject，包 catch 成「没得挑」。
   */
  list(): Promise<PickerMachine[]>;
  /** 挑目录用的传输，递给包里的目录选择器。 */
  fs: ProjectFsPort;
  /**
   * 项目建出来之后，把路径写到那台机器上。
   *
   * 递整条 machine 而不是一个 id：写往哪去由那台机器是哪一类决定（agentred 的路径
   * 服务端直写，桌面端的要经中继喊它自己写），这是一件只有宿主知道的 wire 事实 ——
   * 与 `ProjectSettingsPorts.setMachinePath` 同一条理由。
   */
  setPath(
    projectId: string,
    machine: PickerMachine,
    path: string,
  ): Promise<ProjectWriteOutcome>;
}

export interface ProjectCreatePorts {
  create(draft: ProjectCreateDraft): Promise<ProjectCreateOutcome>;
  /**
   * 挂了才有「机器与路径」那一格。桌面端不挂 —— 一次只配一台机器，配第二台仍走
   * 项目设置里的「机器与路径」那一节，那里本来就是干这个的。
   */
  machines?: ProjectCreateMachinesPort;
  /**
   * 宿主自己那台机器的原生目录对话框。**挂了才有「本机路径」那一格**，
   * web 宿主不挂 —— 没有那个 port 就没有那个入口，不用 `isDesktop` 分支。
   */
  pickLocalDirectory?(): Promise<string | null>;
  /**
   * 探一探这个本机目录是不是 git 仓库。可选：只有摸得到本机文件系统的宿主挂得上。
   * 返回 null = 探不出来，此时什么都不标（编一个「不是仓库」比不说更糟）。
   */
  probeGitRepo?(path: string): Promise<ProjectGitInfo | null>;
}

export interface ProjectDeletePorts {
  deleteProject(projectId: string): Promise<ProjectWriteOutcome>;
}
