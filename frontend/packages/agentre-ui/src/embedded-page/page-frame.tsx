import * as React from "react";

type PageFrameProps = {
  /** 内嵌框的标题，读屏靠它知道是什么页面、在哪台设备上。 */
  title: string;
  sandbox: string;
  /** 浏览器权限（iframe 的 allow）；缺省一项都不给。 */
  allow?: string;
  onLoad?: () => void;
  /** 只藏起来：不卸载，页面也不重新加载。 */
  hidden?: boolean;
} & (
  | { url: string; html?: undefined }
  | { /** 整页 HTML（srcdoc）。 */ html: string; url?: undefined }
);

/** 内嵌别人的页面都用这一个 iframe：不许它换掉 Agentre 顶层页面，也不让它拿到宿主的源。 */
export const PageFrame = React.forwardRef<HTMLIFrameElement, PageFrameProps>(
  function PageFrame(
    { title, url, html, sandbox, allow, onLoad, hidden = false },
    ref,
  ) {
    return (
      <iframe
        ref={ref}
        title={title}
        src={url}
        srcDoc={html}
        sandbox={allowedSandbox(sandbox, html !== undefined)}
        allow={allow}
        onLoad={onLoad}
        // 被嵌页面没设背景色时按浏览器默认画布色显示（系统色，不是主题 token）。
        style={{
          backgroundColor: "Canvas",
          colorScheme: "light",
          display: hidden ? "none" : undefined,
        }}
        className="min-h-0 w-full flex-1 border-0"
      />
    );
  },
);

/**
 * 顶层导航永远不给：页面会把整个 Agentre 换掉。srcdoc 的源就是宿主自己的源，给了
 * allow-same-origin 页面就能读写 Agentre。
 */
function allowedSandbox(sandbox: string, inline: boolean): string {
  return sandbox
    .split(/\s+/)
    .filter(
      (token) =>
        !token.startsWith("allow-top-navigation") &&
        !(inline && token === "allow-same-origin"),
    )
    .join(" ");
}

export function isHttpUrl(raw: string): boolean {
  try {
    return ["http:", "https:"].includes(new URL(raw).protocol);
  } catch {
    return false;
  }
}
