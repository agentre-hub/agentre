import { describe, expect, it } from "vitest";

import { extractMentionAgentIds } from "../mentions";
import type { ReviewAgent } from "../types";

const BOB: ReviewAgent = {
  kind: "agent",
  id: "agent-bob",
  name: "Bob",
  color: "agent-1",
};

const BOB_PRO: ReviewAgent = {
  kind: "agent",
  id: "agent-bob-pro",
  name: "Bob Pro",
  color: "agent-2",
};

const ALICE: ReviewAgent = {
  kind: "agent",
  id: "agent-alice",
  name: "Alice",
  color: "agent-3",
};

const BOB_DUP: ReviewAgent = {
  kind: "agent",
  id: "agent-bob-2",
  name: "Bob",
  color: "agent-4",
};

describe("extractMentionAgentIds", () => {
  it("Given overlapping agent names When text mentions the longer name Then longest name wins", () => {
    expect(
      extractMentionAgentIds("Please check @Bob Pro and @Bob", [BOB, BOB_PRO]),
    ).toEqual(["agent-bob-pro", "agent-bob"]);
  });

  it("Given email addresses or words containing @name When extracting Then does not match inside another word or email", () => {
    expect(
      extractMentionAgentIds(
        "contact user@Bob.com or foo@Bob or @Bobby or a.b@Alice",
        [BOB, ALICE],
      ),
    ).toEqual([]);
  });

  it("Given valid punctuation or CJK boundaries around @name When extracting Then matches and deduplicates in order", () => {
    expect(
      extractMentionAgentIds("请@Alice，看看这个，还有(@Bob)和@Alice。", [
        BOB,
        ALICE,
      ]),
    ).toEqual(["agent-alice", "agent-bob"]);
  });

  it("Given two agents with the same name When one was picked in the picker Then resolves to the picked agent id", () => {
    const picked = new Map<string, string>([["Bob", "agent-bob-2"]]);
    expect(
      extractMentionAgentIds("Ask @Bob to review", [BOB, BOB_DUP], picked),
    ).toEqual(["agent-bob-2"]);
  });

  it("Given no mentions or empty agents When extracting Then returns empty array", () => {
    expect(extractMentionAgentIds("No mentions here", [BOB])).toEqual([]);
    expect(extractMentionAgentIds("@Bob", [])).toEqual([]);
  });
});
