// 跨路由 turn 落定后的善后:done / error / aborted / closed / steer_consumed 各自的收尾。
//
// store 在每轮结束时给该 sessionId 自增 doneTick。这里只关心「当前正在显示」的会话:抓最新
// 的 lastDoneEvent,reload 一次 useChatSession 把后端写好的最终 blocks(穿插顺序)拉回来,
// 再做 error 文案那类副作用。
//
// 两件事刻意不在这里做:
//   - MarkChatSessionRead 不在这里调 —— 由 chat-panel 那个 active-gated effect 在
//     reloadSession 拉到新的 session.lastMessageAt 之后自动触发(隐藏 tab active=false
//     不该被标已读)。
//   - closed 单独出现(没先来 done/error)不算 turn 结束:不 reload、也不动 errorText。
//
// 后台 subagent 活动的收尾也自增 doneTick,但不算一轮(turnDoneTick 不动):只重载本会话,
// 不刷侧栏。它不改会话的顺序与状态,后台任务数另有 chat:background-work 推送;而一次侧栏
// 刷新要把每个打开过的项目组各查一遍,子代理一多就把库压满。
//
// 第一次 mount 时 doneTick=0,什么都不做(用 ref 跳过首次)。
import * as React from "react";

import type { ChatMessage } from "@/hooks/use-chat-session";
import { useSessionStatusStore } from "@/stores/session-status-store";

import { applySteerConsumed, applyTurnEnd } from "./stream-view";

export function useTurnSettledCleanup({
  sessionId,
  setMessages,
  reloadSession,
  onSidebarShouldReload,
}: {
  sessionId: number;
  setMessages: React.Dispatch<React.SetStateAction<ChatMessage[]>>;
  reloadSession: () => Promise<void>;
  onSidebarShouldReload?: () => void;
}): void {
  // 这条 store 订阅只喂本 hook:谁读 doneTick / lastDoneEvent 谁去订阅(组件原先在
  // 自己身上订阅,抽出来之后那份订阅就没有第二个读者了)。
  //   每次 turn 结束(done/error/aborted/closed/steer_consumed)bumpDone 自增 doneTick,
  //   下面的 lastSeenDoneTickRef effect 据此触发 reload + 副作用。
  const liveStatus = useSessionStatusStore((s) =>
    sessionId ? (s.statuses.get(sessionId) ?? null) : null,
  );
  const doneTick = liveStatus?.doneTick ?? 0;
  const turnDoneTick = liveStatus?.turnDoneTick ?? 0;
  const lastDoneEvent = liveStatus?.lastDoneEvent ?? null;

  const lastSeenDoneTickRef = React.useRef(doneTick);
  const lastSeenTurnDoneTickRef = React.useRef(turnDoneTick);
  React.useEffect(() => {
    if (!sessionId) return;
    if (doneTick === lastSeenDoneTickRef.current) return;
    lastSeenDoneTickRef.current = doneTick;
    // 同一次渲染里可能既有一轮结束、又有后台活动收尾,所以看计数,不看最后那条事件。
    const turnEnded = turnDoneTick !== lastSeenTurnDoneTickRef.current;
    lastSeenTurnDoneTickRef.current = turnDoneTick;
    const ev = lastDoneEvent;
    if (!ev) return;
    if (ev.kind === "steer_consumed") {
      setMessages((prev) => applySteerConsumed(prev, ev));
      void reloadSession();
      onSidebarShouldReload?.();
    } else if (
      ev.kind === "done" ||
      ev.kind === "error" ||
      ev.kind === "aborted"
    ) {
      // 后端在发终态前已经落库,reload 拿得到最终顺序。
      //
      // 但不能只靠 reload:finishStream 是同步的,liveDelta / liveBlocks 当场清零,
      // 而 messages 里那条 assistant 还是发送时插的空占位(blocks: [])——
      // 中间那段 LoadChatSession 往返里,最后一轮的正文整段消失、行数塌陷,
      // 响应回来才重新长出来。终态事件本身就带着收尾的行,先同步落表,空窗就没了;
      // 失败原因(还没开始流式就失败的一轮连提问)也是这样立刻可见。reload 仍要发 ——
      // 本轮可能还改了别的行(user 消息、subagent 子行、审批块)。
      //
      // aborted 走同一条路:后端已经把 partial 内容写入 DB 且 errorText 为空;
      // 不调 MarkRead(abort 不是「用户已读完」语义)。
      setMessages((prev) => applyTurnEnd(prev, ev));
      void reloadSession();
      if (turnEnded) onSidebarShouldReload?.();
    } else if (ev.kind === "closed") {
      // closed 单独出现(没先来 done/error)通常意味着 wails 端被关掉,不算 turn 结束,
      // 不主动 reload 也不动 errorText —— 与旧版行为对齐。
    }
  }, [
    doneTick,
    lastDoneEvent,
    onSidebarShouldReload,
    reloadSession,
    sessionId,
    setMessages,
    turnDoneTick,
  ]);
}
