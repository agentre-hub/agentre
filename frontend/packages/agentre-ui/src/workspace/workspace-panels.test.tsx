import { render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it, vi } from "vitest";

import {
  ChangesPanel,
  DirectoryPanel,
  GitView,
  createWorkspaceError,
  type WorkRootsSnapshot,
  type WorkRootsSource,
  type WorkspaceGitChangesResult,
  type WorkspaceGitState,
  type WorkspaceListDirResult,
  type WorkspacePort,
  type WorkspaceSearchFilesResult,
} from "./index";

function createFakePort(
  overrides: Partial<WorkspacePort> = {},
): WorkspacePort & {
  listDir: ReturnType<typeof vi.fn<WorkspacePort["listDir"]>>;
  searchFiles: ReturnType<typeof vi.fn<WorkspacePort["searchFiles"]>>;
  gitChanges: ReturnType<typeof vi.fn<WorkspacePort["gitChanges"]>>;
  gitState: ReturnType<typeof vi.fn<WorkspacePort["gitState"]>>;
} {
  return {
    listDir: vi.fn<WorkspacePort["listDir"]>(
      overrides.listDir ??
        (async (): Promise<WorkspaceListDirResult> => ({
          entries: [],
          truncated: false,
        })),
    ),
    searchFiles: vi.fn<WorkspacePort["searchFiles"]>(
      overrides.searchFiles ??
        (async (): Promise<WorkspaceSearchFilesResult> => ({
          hits: [],
          truncated: false,
        })),
    ),
    gitChanges: vi.fn<WorkspacePort["gitChanges"]>(
      overrides.gitChanges ??
        (async (): Promise<WorkspaceGitChangesResult> => ({
          notARepo: false,
          truncated: false,
          changes: [],
        })),
    ),
    gitState: vi.fn<WorkspacePort["gitState"]>(
      overrides.gitState ??
        (async (): Promise<WorkspaceGitState> => ({
          branch: "",
          notARepo: true,
        })),
    ),
  };
}

function createFakeWorkRoots(initial: WorkRootsSnapshot): WorkRootsSource & {
  update: (next: WorkRootsSnapshot) => void;
} {
  let snapshot = initial;
  const listeners = new Set<() => void>();
  return {
    getSnapshot: () => snapshot,
    subscribe: (cb) => {
      listeners.add(cb);
      return () => {
        listeners.delete(cb);
      };
    },
    update: (next) => {
      snapshot = next;
      for (const cb of listeners) cb();
    },
  };
}

function deferred<T>() {
  let resolve!: (value: T) => void;
  let reject!: (reason?: unknown) => void;
  const promise = new Promise<T>((res, rej) => {
    resolve = res;
    reject = rej;
  });
  return { promise, resolve, reject };
}

describe("ChangesPanel (shared)", () => {
  it("Given a pending gitChanges request, When rendered, Then shows loading state", () => {
    const d = deferred<WorkspaceGitChangesResult>();
    const port = createFakePort({ gitChanges: () => d.promise });

    render(<ChangesPanel port={port} sourceKey="s1" />);

    expect(screen.getByRole("status")).toHaveTextContent(/loading/i);
    expect(port.gitChanges).toHaveBeenCalledWith({ root: "" });
  });

  it("Given no uncommitted changes, When loaded, Then shows empty state", async () => {
    const port = createFakePort({
      gitChanges: async () => ({
        notARepo: false,
        truncated: false,
        changes: [],
      }),
    });

    render(<ChangesPanel port={port} sourceKey="s1" />);

    expect(
      await screen.findByText(/the working tree is clean/i),
    ).toBeInTheDocument();
  });

  it("Given a generic error with raw English machine text, When loaded, Then hides raw error text and allows retry", async () => {
    const port = createFakePort();
    port.gitChanges
      .mockRejectedValueOnce(new Error("ECONNREFUSED 127.0.0.1:7456"))
      .mockResolvedValueOnce({
        notARepo: false,
        truncated: false,
        changes: [
          {
            path: "src/app.ts",
            status: "modified",
            added: 3,
            deleted: 1,
            binary: false,
          },
        ],
      });

    render(<ChangesPanel port={port} sourceKey="s1" />);

    expect(
      await screen.findByText(/failed to read git changes/i),
    ).toBeInTheDocument();
    expect(screen.queryByText(/ECONNREFUSED/)).not.toBeInTheDocument();

    await userEvent.click(screen.getByRole("button", { name: /retry/i }));
    expect(await screen.findByText("app.ts")).toBeInTheDocument();
    expect(port.gitChanges).toHaveBeenCalledTimes(2);
  });

  it("Given an offline error, When loaded, Then shows device offline state and allows retry", async () => {
    const port = createFakePort();
    port.gitChanges
      .mockRejectedValueOnce(createWorkspaceError("offline"))
      .mockResolvedValueOnce({
        notARepo: false,
        truncated: false,
        changes: [
          {
            path: "README.md",
            status: "added",
            added: 5,
            deleted: 0,
            binary: false,
          },
        ],
      });

    render(<ChangesPanel port={port} sourceKey="s1" />);

    expect(await screen.findByText(/device is offline/i)).toBeInTheDocument();

    await userEvent.click(screen.getByRole("button", { name: /retry/i }));
    expect(await screen.findByText("README.md")).toBeInTheDocument();
    expect(port.gitChanges).toHaveBeenCalledTimes(2);
  });

  it("Given sourceKey changes while a request is in flight, When stale response resolves, Then it is discarded", async () => {
    const first = deferred<WorkspaceGitChangesResult>();
    const second = deferred<WorkspaceGitChangesResult>();
    const port = createFakePort();
    port.gitChanges
      .mockReturnValueOnce(first.promise)
      .mockReturnValueOnce(second.promise);

    const { rerender } = render(<ChangesPanel port={port} sourceKey="s1" />);
    rerender(<ChangesPanel port={port} sourceKey="s2" />);

    second.resolve({
      notARepo: false,
      truncated: false,
      changes: [{ path: "new.ts", status: "added" }],
    });
    expect(await screen.findByText("new.ts")).toBeInTheDocument();

    first.resolve({
      notARepo: false,
      truncated: false,
      changes: [{ path: "stale.ts", status: "modified" }],
    });
    await new Promise((r) => setTimeout(r, 10));
    expect(screen.queryByText("stale.ts")).not.toBeInTheDocument();
    expect(screen.getByText("new.ts")).toBeInTheDocument();
  });

  it("Given desktop-only callbacks are omitted, When row menu opens, Then desktop actions are hidden", async () => {
    const port = createFakePort({
      gitChanges: async () => ({
        notARepo: false,
        truncated: false,
        changes: [{ path: "src/index.ts", status: "modified" }],
      }),
    });
    const onPreview = vi.fn();

    render(
      <ChangesPanel port={port} sourceKey="s1" fileActions={{ onPreview }} />,
    );

    await screen.findByText("index.ts");
    const row = screen.getByTestId("git-row");
    await userEvent.click(
      row.querySelector("button[aria-label='More actions']")!,
    );

    expect(await screen.findByText("Preview")).toBeInTheDocument();
    expect(screen.queryByText("Open with default app")).not.toBeInTheDocument();
    expect(screen.queryByText("Show in file manager")).not.toBeInTheDocument();
    expect(screen.queryByText("Copy absolute path")).not.toBeInTheDocument();
  });

  it("Given the session has no working directory, When rendered, Then shows the no-cwd notice and does not fetch", () => {
    const port = createFakePort();

    render(<ChangesPanel port={port} sourceKey="s1" cwd="" />);

    expect(
      screen.getByText(/this session has no working directory/i),
    ).toBeInTheDocument();
    expect(
      screen.queryByText(/isn't a git repository/i),
    ).not.toBeInTheDocument();
    expect(port.gitChanges).not.toHaveBeenCalled();
  });

  it("Given workRoots reports no active root and no cwd, When rendered, Then shows the no-cwd notice and does not fetch", () => {
    const port = createFakePort();
    const workRoots = createFakeWorkRoots({ current: "", rootArg: "" });

    render(<ChangesPanel port={port} sourceKey="s1" workRoots={workRoots} />);

    expect(
      screen.getByText(/this session has no working directory/i),
    ).toBeInTheDocument();
    expect(port.gitChanges).not.toHaveBeenCalled();
  });

  it("Given workRoots source updates rootArg, When changed, Then refetches with new root", async () => {
    const port = createFakePort({
      gitChanges: async ({ root }) => ({
        notARepo: false,
        truncated: false,
        changes: [{ path: root ? "wt.ts" : "main.ts", status: "modified" }],
      }),
    });
    const workRoots = createFakeWorkRoots({
      current: "/repo",
      rootArg: "",
    });

    render(<ChangesPanel port={port} sourceKey="s1" workRoots={workRoots} />);

    expect(await screen.findByText("main.ts")).toBeInTheDocument();

    workRoots.update({ current: "/repo-wt", rootArg: "/repo-wt" });
    expect(await screen.findByText("wt.ts")).toBeInTheDocument();
    expect(port.gitChanges).toHaveBeenLastCalledWith({ root: "/repo-wt" });
  });
});

describe("GitView (shared)", () => {
  it("Given no working directory, When rendered, Then shows the no-cwd notice instead of the git state", () => {
    render(
      <GitView
        cwd=""
        view="tree"
        state={{ status: "loading" }}
        onRetry={() => {}}
      />,
    );

    expect(
      screen.getByText(/this session has no working directory/i),
    ).toBeInTheDocument();
  });
});

describe("DirectoryPanel (shared)", () => {
  it("Given a pending listDir request, When rendered, Then shows loading state", () => {
    const d = deferred<WorkspaceListDirResult>();
    const port = createFakePort({ listDir: () => d.promise });

    render(<DirectoryPanel port={port} sourceKey="s1" />);

    expect(screen.getByRole("status")).toHaveTextContent(/loading/i);
    expect(port.listDir).toHaveBeenCalledWith({
      root: "",
      relPath: "",
      showIgnored: false,
    });
  });

  it("Given an empty directory, When loaded, Then shows empty state", async () => {
    const port = createFakePort({
      listDir: async () => ({ entries: [], truncated: false }),
    });

    render(<DirectoryPanel port={port} sourceKey="s1" />);

    expect(
      await screen.findByText(/this directory is empty/i),
    ).toBeInTheDocument();
  });

  it("Given a generic error with raw English machine text, When loaded, Then hides raw error text and allows retry", async () => {
    const port = createFakePort();
    port.listDir
      .mockRejectedValueOnce(new Error("dial tcp: connection refused"))
      .mockResolvedValueOnce({
        entries: [{ name: "main.go", isDir: false }],
        truncated: false,
      });

    render(<DirectoryPanel port={port} sourceKey="s1" />);

    expect(
      await screen.findByText(/failed to read the directory/i),
    ).toBeInTheDocument();
    expect(screen.queryByText(/dial tcp/)).not.toBeInTheDocument();

    await userEvent.click(screen.getByRole("button", { name: /retry/i }));
    expect(await screen.findByText("main.go")).toBeInTheDocument();
    expect(port.listDir).toHaveBeenCalledTimes(2);
  });

  it("Given an offline error, When loaded, Then shows device offline state and allows retry", async () => {
    const port = createFakePort();
    port.listDir
      .mockRejectedValueOnce(createWorkspaceError("offline"))
      .mockResolvedValueOnce({
        entries: [{ name: "go.mod", isDir: false }],
        truncated: false,
      });

    render(<DirectoryPanel port={port} sourceKey="s1" />);

    expect(await screen.findByText(/device is offline/i)).toBeInTheDocument();

    await userEvent.click(screen.getByRole("button", { name: /retry/i }));
    expect(await screen.findByText("go.mod")).toBeInTheDocument();
    expect(port.listDir).toHaveBeenCalledTimes(2);
  });

  it("Given sourceKey changes while listDir is in flight, When stale response resolves, Then it is discarded", async () => {
    const first = deferred<WorkspaceListDirResult>();
    const second = deferred<WorkspaceListDirResult>();
    const port = createFakePort();
    port.listDir
      .mockReturnValueOnce(first.promise)
      .mockReturnValueOnce(second.promise);

    const { rerender } = render(<DirectoryPanel port={port} sourceKey="s1" />);
    rerender(<DirectoryPanel port={port} sourceKey="s2" />);

    second.resolve({
      entries: [{ name: "fresh.ts", isDir: false }],
      truncated: false,
    });
    expect(await screen.findByText("fresh.ts")).toBeInTheDocument();

    first.resolve({
      entries: [{ name: "stale.ts", isDir: false }],
      truncated: false,
    });
    await waitFor(() =>
      expect(screen.getByText("fresh.ts")).toBeInTheDocument(),
    );
    expect(screen.queryByText("stale.ts")).not.toBeInTheDocument();
  });

  it("Given desktop-only callbacks are omitted, When directory row menu opens, Then desktop actions are hidden", async () => {
    const port = createFakePort({
      listDir: async () => ({
        entries: [{ name: "notes.md", isDir: false }],
        truncated: false,
      }),
    });

    render(<DirectoryPanel port={port} sourceKey="s1" />);

    await screen.findByText("notes.md");
    const row = screen.getByTestId("directory-row");
    await userEvent.click(
      row.querySelector("button[aria-label='More actions']")!,
    );

    expect(await screen.findByText("Copy relative path")).toBeInTheDocument();
    expect(screen.queryByText("Open with default app")).not.toBeInTheDocument();
    expect(screen.queryByText("Show in file manager")).not.toBeInTheDocument();
    expect(screen.queryByText("Copy absolute path")).not.toBeInTheDocument();
  });
});
