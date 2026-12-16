// 通用路由离开守卫：桌面端使用 MemoryRouter（没有 Data Router 的 useBlocker），
// 在路由器层包一层 navigator，让任意页面在有未保存编辑时按需拦截所有应用内导航
// （侧栏点击、快捷键、命令面板、组件内 navigate / Link / Navigate），不耦合具体业务页。

import * as React from "react";
import {
  UNSAFE_NavigationContext,
  resolvePath,
  useLocation,
  type NavigateOptions,
  type Navigator,
  type To,
} from "react-router-dom";

export interface RouteLeaveRequest {
  /** 当前所在路径（pathname）。 */
  fromPathname: string;
  /** 目标路径（pathname）；历史回退 / 前进（navigate(delta)）时为 null。 */
  toPathname: string | null;
  /** 确认离开后放行原本那次导航（完整保留 pathname / search / hash / state / replace / delta）。 */
  proceed: () => void;
}

/**
 * 离开守卫回调：返回 `true` 表示本次导航已被拦下（由调用方决定何时调 `req.proceed()`）；
 * 返回 `false` 表示放行。
 */
export type RouteLeaveGuard = (req: RouteLeaveRequest) => boolean;

type RegisterGuard = (guard: RouteLeaveGuard) => () => void;

const RouteLeaveGuardContext = React.createContext<RegisterGuard | null>(null);

/**
 * 挂在 `<MemoryRouter>` 内侧，为整棵路由子树提供单一离开拦截点。
 * `navigator` 引用仅随外层 `navigator` 变化，避免引发下游 `useNavigate` 抖动。
 */
export function RouteLeaveGuardProvider({
  children,
}: {
  children: React.ReactNode;
}) {
  const navCtx = React.useContext(UNSAFE_NavigationContext);
  const location = useLocation();
  const locationRef = React.useRef(location);
  const guardsRef = React.useRef(new Set<RouteLeaveGuard>());

  React.useLayoutEffect(() => {
    locationRef.current = location;
  }, [location]);

  const register = React.useCallback<RegisterGuard>((guard) => {
    const guards = guardsRef.current;
    guards.add(guard);
    return () => {
      guards.delete(guard);
    };
  }, []);

  const rawNavigator = navCtx.navigator;
  const guardedNavigator = React.useMemo<Navigator>(() => {
    const runIntercept = (
      toPathname: string | null,
      perform: () => void,
    ): boolean => {
      if (guardsRef.current.size === 0) return false;
      const fromPathname = locationRef.current.pathname;
      let proceeded = false;
      const proceed = () => {
        if (proceeded) return;
        proceeded = true;
        perform();
      };
      for (const guard of [...guardsRef.current]) {
        if (guard({ fromPathname, toPathname, proceed })) {
          return true;
        }
      }
      return false;
    };

    const targetPathnameOf = (to: To): string =>
      resolvePath(to, locationRef.current.pathname).pathname;

    return {
      createHref: (to) => rawNavigator.createHref(to),
      ...(rawNavigator.encodeLocation
        ? { encodeLocation: (to: To) => rawNavigator.encodeLocation!(to) }
        : {}),
      push(to: To, state?: unknown, opts?: NavigateOptions) {
        if (
          !runIntercept(targetPathnameOf(to), () =>
            rawNavigator.push(to, state, opts),
          )
        ) {
          rawNavigator.push(to, state, opts);
        }
      },
      replace(to: To, state?: unknown, opts?: NavigateOptions) {
        if (
          !runIntercept(targetPathnameOf(to), () =>
            rawNavigator.replace(to, state, opts),
          )
        ) {
          rawNavigator.replace(to, state, opts);
        }
      },
      go(delta: number) {
        if (delta === 0) {
          rawNavigator.go(delta);
          return;
        }
        if (!runIntercept(null, () => rawNavigator.go(delta))) {
          rawNavigator.go(delta);
        }
      },
    };
  }, [rawNavigator]);

  const nextNavCtx = React.useMemo(
    () => ({ ...navCtx, navigator: guardedNavigator }),
    [navCtx, guardedNavigator],
  );

  return (
    <RouteLeaveGuardContext.Provider value={register}>
      <UNSAFE_NavigationContext.Provider value={nextNavCtx}>
        {children}
      </UNSAFE_NavigationContext.Provider>
    </RouteLeaveGuardContext.Provider>
  );
}

/**
 * 在当前路由下注册一个离开守卫；传入 `null` 或卸载时自动注销。
 * 未挂在 `<RouteLeaveGuardProvider>` 内时静默降级为无操作，便于页面独立单测。
 */
export function useRouteLeaveGuard(guard: RouteLeaveGuard | null): void {
  const register = React.useContext(RouteLeaveGuardContext);
  const guardRef = React.useRef(guard);

  React.useLayoutEffect(() => {
    guardRef.current = guard;
  }, [guard]);

  const active = guard !== null;
  React.useLayoutEffect(() => {
    if (!register || !active) return;
    return register((req) => guardRef.current?.(req) ?? false);
  }, [register, active]);
}
