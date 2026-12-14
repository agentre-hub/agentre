import * as React from "react";
import { useNavigate, useParams } from "react-router-dom";

import {
  ReviewDetailPage,
  ReviewListPage,
  type ReviewDetailPageProps,
  type ReviewNav,
} from "@agentre-hub/agentre-ui";

import { GetReview, OpenPath } from "../../../../wailsjs/go/app/App";
import { useChatTabsStore } from "@/stores/chat-tabs-store";

import { createDesktopReviewPorts } from "./review-ports-desktop";

/**
 * 把本机宿主仓库根路径与审阅里的相对路径拼成可交给 OpenPath 的绝对路径；
 * 拒绝空路径或带 `..` 穿越的路径。
 */
export function joinHostFilePath(hostPath: string, relPath: string): string {
  const base = hostPath.trim();
  const rel = relPath.trim();
  if (!base || !rel) return "";
  const segments = rel.split(/[\\/]+/);
  if (segments.some((seg) => seg === "..")) return "";
  const sep = base.includes("\\") && !base.includes("/") ? "\\" : "/";
  const trimmedBase = base.replace(/[\\/]+$/, "");
  const trimmedRel = rel.replace(/^[\\/]+/, "");
  return `${trimmedBase}${sep}${trimmedRel}`;
}

/**
 * 桌面端审阅页容器，同时承接 `/reviews` 与 `/reviews/:id`。
 *
 * 列表页在进入详情时保持挂载（仅隐藏），返回时自然保留筛选条件与滚动位置。
 */
export function ReviewsPage() {
  const params = useParams();
  const navigate = useNavigate();
  const rawTail = params["*"] ?? "";
  const detailId = rawTail ? decodeURIComponent(rawTail.split("/")[0]) : "";

  const ports = React.useMemo(() => createDesktopReviewPorts(), []);

  // 仅当当前审阅的代码宿主是本机且具备本机路径时，才提供「用默认应用打开」。
  const [localHostPath, setLocalHostPath] = React.useState<string>("");
  React.useEffect(() => {
    if (!detailId) {
      setLocalHostPath("");
      return;
    }
    let cancelled = false;
    void GetReview(detailId)
      .then((dto) => {
        if (cancelled) return;
        if (dto?.review?.hostIsLocal && dto.review.hostPath) {
          setLocalHostPath(dto.review.hostPath);
        } else {
          setLocalHostPath("");
        }
      })
      .catch(() => {
        if (!cancelled) setLocalHostPath("");
      });
    return () => {
      cancelled = true;
    };
  }, [detailId]);

  const fileActions = React.useMemo<
    ReviewDetailPageProps["fileActions"]
  >(() => {
    if (!localHostPath) return undefined;
    return {
      openWith: (relPath: string) => {
        const full = joinHostFilePath(localHostPath, relPath);
        if (full) {
          void OpenPath(full);
        }
      },
    };
  }, [localHostPath]);

  const nav = React.useMemo<ReviewNav>(
    () => ({
      toList: () => navigate("/reviews"),
      toDetail: (id: string) => navigate(`/reviews/${encodeURIComponent(id)}`),
      openSession: (sessionId: string) => {
        const sid = Number(sessionId);
        if (Number.isInteger(sid) && sid > 0) {
          useChatTabsStore.getState().openSession(sid);
          navigate("/chat");
        }
      },
      openTask: (taskId: string) => {
        navigate(`/issues?issue=${encodeURIComponent(taskId)}`);
      },
    }),
    [navigate],
  );

  return (
    <main className="flex min-h-0 min-w-0 flex-1 flex-col overflow-hidden bg-background">
      <div
        className="min-h-0 min-w-0 flex-1 flex-col overflow-hidden"
        style={{ display: detailId ? "none" : "flex" }}
      >
        <ReviewListPage ports={ports} nav={nav} className="min-h-0 flex-1" />
      </div>
      {detailId ? (
        <ReviewDetailPage
          key={detailId}
          id={detailId}
          ports={ports}
          nav={nav}
          fileActions={fileActions}
          className="min-h-0 flex-1"
        />
      ) : null}
    </main>
  );
}
