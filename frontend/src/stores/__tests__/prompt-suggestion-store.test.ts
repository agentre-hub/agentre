import { beforeEach, describe, expect, it } from "vitest";

import { usePromptSuggestionStore } from "../prompt-suggestion-store";

describe("usePromptSuggestionStore", () => {
  beforeEach(() => {
    usePromptSuggestionStore.getState().__reset();
  });

  it("stores trimmed suggestion per session and ignores blank values", () => {
    const store = usePromptSuggestionStore.getState();
    store.setSuggestion(10, "  Run make test  ");
    expect(usePromptSuggestionStore.getState().suggestions.get(10)).toBe(
      "Run make test",
    );

    store.setSuggestion(10, "   ");
    expect(usePromptSuggestionStore.getState().suggestions.get(10)).toBe(
      "Run make test",
    );
  });

  it("clears only the targeted session", () => {
    const store = usePromptSuggestionStore.getState();
    store.setSuggestion(10, "First");
    store.setSuggestion(20, "Second");

    store.clearSuggestion(10);
    expect(
      usePromptSuggestionStore.getState().suggestions.get(10),
    ).toBeUndefined();
    expect(usePromptSuggestionStore.getState().suggestions.get(20)).toBe(
      "Second",
    );
  });
});
