import { readFileSync } from "node:fs";
import { dirname, resolve } from "node:path";
import { fileURLToPath } from "node:url";
import { describe, expect, it } from "vitest";

import {
  FlowBudget,
  FlowReceiver,
  FlowSender,
  FlowStreamError,
  type FlowBatch,
  type FlowErrorCode,
  type FlowLimits,
  type FlowOutcome,
} from "../flowstream";

interface JsonLimits {
  bytes: number;
  messages: number;
}

interface JsonOutcome {
  reason: string;
  message?: string;
  code?: number;
}

interface ScenarioStep {
  op: string;
  id?: string;
  target?: string;
  payloads?: string[];
  payload?: string;
  max_batch_bytes?: number;
  async?: boolean;
  seq?: number;
  bytes?: number;
  messages?: number;
  reason?: string;
  message?: string;
  code?: number;
  threshold?: JsonLimits;
  expect_error?: FlowErrorCode;
  expect_seq?: number;
  expect_seqs?: number[];
  expect_payload?: string;
  expect_payloads?: string[];
  expect_acked?: JsonLimits;
  expect_in_flight?: JsonLimits;
  expect_used?: JsonLimits;
  expect_first?: boolean;
  expect_outcome?: JsonOutcome;
  expect_ok?: boolean;
  expect_progress?: JsonLimits;
}

interface Scenario {
  name: string;
  budget?: JsonLimits;
  senders?: Record<string, JsonLimits>;
  receivers?: Record<string, JsonLimits>;
  steps: ScenarioStep[];
}

interface ScenarioFile {
  version: number;
  scenarios: Scenario[];
}

const encoder = new TextEncoder();
const decoder = new TextDecoder();

const here = dirname(fileURLToPath(import.meta.url));
const scenariosPath = resolve(
  here,
  "../../../../../pkg/wire/flowstream/testdata/scenarios.json",
);
const scenarioFile = JSON.parse(
  readFileSync(scenariosPath, "utf8"),
) as ScenarioFile;

function assertFlowError(err: unknown, want: FlowErrorCode | undefined): void {
  if (!want) {
    expect(err).toBeUndefined();
    return;
  }
  expect(err).toBeInstanceOf(FlowStreamError);
  expect((err as FlowStreamError).code).toBe(want);
}

function assertBatchMatches(
  batch: FlowBatch,
  wantSeqs: number[] | undefined,
  wantPayloads: string[] | undefined,
): void {
  if (wantSeqs !== undefined) {
    expect(batch.messages.map((m) => m.seq)).toEqual(wantSeqs);
  }
  if (wantPayloads !== undefined) {
    expect(batch.messages.map((m) => decoder.decode(m.data))).toEqual(
      wantPayloads,
    );
  }
}

async function flushMicrotasks(): Promise<void> {
  for (let i = 0; i < 6; i += 1) {
    await Promise.resolve();
  }
}

describe("flowstream shared scenarios (pkg/wire/flowstream/testdata/scenarios.json)", () => {
  expect(scenarioFile.version).toBe(1);
  expect(scenarioFile.scenarios.length).toBeGreaterThan(0);

  for (const sc of scenarioFile.scenarios) {
    it(sc.name, async () => {
      const budget = sc.budget
        ? new FlowBudget({
            bytes: sc.budget.bytes,
            messages: sc.budget.messages,
          })
        : undefined;
      const senders = new Map<string, FlowSender>();
      for (const [name, lim] of Object.entries(sc.senders ?? {})) {
        senders.set(
          name,
          new FlowSender({ bytes: lim.bytes, messages: lim.messages }, budget),
        );
      }
      const receivers = new Map<string, FlowReceiver>();
      for (const [name, lim] of Object.entries(sc.receivers ?? {})) {
        receivers.set(
          name,
          new FlowReceiver({ bytes: lim.bytes, messages: lim.messages }),
        );
      }

      const pending = new Map<
        string,
        {
          settled: boolean;
          batch?: FlowBatch;
          error?: unknown;
          promise: Promise<void>;
        }
      >();

      try {
        for (const [idx, st] of sc.steps.entries()) {
          switch (st.op) {
            case "send": {
              const s = senders.get(st.target!);
              expect(
                s,
                `step ${idx}: unknown sender ${st.target}`,
              ).toBeDefined();
              const payloads = (st.payloads ?? []).map((p) =>
                encoder.encode(p),
              );
              const maxBatch = st.max_batch_bytes ?? 0;

              if (st.async) {
                expect(
                  st.id,
                  `step ${idx}: async send requires id`,
                ).toBeTruthy();
                const tracker: {
                  settled: boolean;
                  batch?: FlowBatch;
                  error?: unknown;
                  promise: Promise<void>;
                } = {
                  settled: false,
                  promise: Promise.resolve(),
                };
                tracker.promise = s!.acquireBatch(payloads, maxBatch).then(
                  (batch) => {
                    tracker.settled = true;
                    tracker.batch = batch;
                  },
                  (error) => {
                    tracker.settled = true;
                    tracker.error = error;
                  },
                );
                pending.set(st.id!, tracker);
                await flushMicrotasks();
                break;
              }

              let batch: FlowBatch | undefined;
              let sendErr: unknown;
              try {
                batch = await s!.acquireBatch(payloads, maxBatch);
              } catch (err) {
                sendErr = err;
              }
              assertFlowError(sendErr, st.expect_error);
              if (!st.expect_error) {
                assertBatchMatches(batch!, st.expect_seqs, st.expect_payloads);
              }
              if (st.expect_in_flight) {
                expect(s!.inFlight()).toEqual(st.expect_in_flight);
              }
              break;
            }

            case "assert_pending": {
              const tracker = pending.get(st.id!);
              expect(
                tracker,
                `step ${idx}: unknown async op ${st.id}`,
              ).toBeDefined();
              await flushMicrotasks();
              expect(
                tracker!.settled,
                `step ${idx}: expected ${st.id} to stay pending`,
              ).toBe(false);
              break;
            }

            case "wait_send": {
              const tracker = pending.get(st.id!);
              expect(
                tracker,
                `step ${idx}: unknown async op ${st.id}`,
              ).toBeDefined();
              await tracker!.promise;
              pending.delete(st.id!);
              assertFlowError(tracker!.error, st.expect_error);
              if (!st.expect_error) {
                assertBatchMatches(
                  tracker!.batch!,
                  st.expect_seqs,
                  st.expect_payloads,
                );
              }
              break;
            }

            case "ack": {
              const s = senders.get(st.target!);
              expect(
                s,
                `step ${idx}: unknown sender ${st.target}`,
              ).toBeDefined();
              let ackErr: unknown;
              try {
                s!.ack({ bytes: st.bytes ?? 0, messages: st.messages ?? 0 });
              } catch (err) {
                ackErr = err;
              }
              assertFlowError(ackErr, st.expect_error);
              if (st.expect_acked) {
                expect(s!.acked()).toEqual(st.expect_acked);
              }
              if (st.expect_in_flight) {
                expect(s!.inFlight()).toEqual(st.expect_in_flight);
              }
              break;
            }

            case "close_sender": {
              const s = senders.get(st.target!);
              expect(
                s,
                `step ${idx}: unknown sender ${st.target}`,
              ).toBeDefined();
              const outcome: FlowOutcome = {
                reason: st.reason ?? "",
                message: st.message ?? "",
                code: st.code ?? 0,
              };
              const first = s!.close(outcome);
              if (st.expect_first !== undefined) {
                expect(first, `step ${idx}`).toBe(st.expect_first);
              }
              if (st.expect_outcome) {
                expect(s!.isClosed()).toBe(true);
                expect(s!.outcome()).toEqual({
                  reason: st.expect_outcome.reason,
                  message: st.expect_outcome.message ?? "",
                  code: st.expect_outcome.code ?? 0,
                });
              }
              break;
            }

            case "assert_budget": {
              expect(budget, `step ${idx}: no budget configured`).toBeDefined();
              expect(budget!.used()).toEqual(st.expect_used);
              break;
            }

            case "deliver": {
              const r = receivers.get(st.target!);
              expect(
                r,
                `step ${idx}: unknown receiver ${st.target}`,
              ).toBeDefined();
              let deliverErr: unknown;
              try {
                r!.deliver(st.seq ?? 0, encoder.encode(st.payload ?? ""));
              } catch (err) {
                deliverErr = err;
              }
              assertFlowError(deliverErr, st.expect_error);
              break;
            }

            case "take": {
              const r = receivers.get(st.target!);
              expect(
                r,
                `step ${idx}: unknown receiver ${st.target}`,
              ).toBeDefined();
              let msg: { seq: number; data: Uint8Array } | undefined;
              let takeErr: unknown;
              try {
                msg = await r!.take();
              } catch (err) {
                takeErr = err;
              }
              assertFlowError(takeErr, st.expect_error);
              if (!st.expect_error) {
                if (st.expect_seq !== undefined) {
                  expect(msg!.seq).toBe(st.expect_seq);
                }
                if (st.expect_payload !== undefined) {
                  expect(decoder.decode(msg!.data)).toBe(st.expect_payload);
                }
              }
              break;
            }

            case "receiver_ack": {
              const r = receivers.get(st.target!);
              expect(
                r,
                `step ${idx}: unknown receiver ${st.target}`,
              ).toBeDefined();
              const res = st.threshold
                ? r!.ackIf({
                    bytes: st.threshold.bytes,
                    messages: st.threshold.messages,
                  })
                : r!.ack();
              if (st.expect_ok !== undefined) {
                expect(res.ok, `step ${idx}`).toBe(st.expect_ok);
              }
              if (st.expect_progress) {
                expect(res.progress, `step ${idx}`).toEqual(st.expect_progress);
              }
              break;
            }

            case "close_receiver": {
              const r = receivers.get(st.target!);
              expect(
                r,
                `step ${idx}: unknown receiver ${st.target}`,
              ).toBeDefined();
              const outcome: FlowOutcome = {
                reason: st.reason ?? "",
                message: st.message ?? "",
                code: st.code ?? 0,
              };
              const first = r!.close(outcome);
              if (st.expect_first !== undefined) {
                expect(first, `step ${idx}`).toBe(st.expect_first);
              }
              if (st.expect_outcome) {
                expect(r!.isClosed()).toBe(true);
                expect(r!.outcome()).toEqual({
                  reason: st.expect_outcome.reason,
                  message: st.expect_outcome.message ?? "",
                  code: st.expect_outcome.code ?? 0,
                });
              }
              break;
            }

            default:
              throw new Error(`step ${idx}: unknown op ${st.op}`);
          }
        }
      } finally {
        for (const s of senders.values()) {
          s.close({ reason: "cleanup" });
        }
        for (const r of receivers.values()) {
          r.close({ reason: "cleanup" });
        }
        await Promise.all([...pending.values()].map((p) => p.promise));
      }
    });
  }
});

describe("flowstream edge cases", () => {
  it("Given a sender blocked on budget, When aborted via signal, Then unblocks with canceled without leaking budget", async () => {
    const budget = new FlowBudget({ bytes: 10, messages: 2 });
    const s1 = new FlowSender({ bytes: 10, messages: 2 }, budget);
    const s2 = new FlowSender({ bytes: 10, messages: 2 }, budget);

    await s1.acquire(encoder.encode("1234567890"));
    expect(budget.used()).toEqual({ bytes: 10, messages: 1 });

    const ac = new AbortController();
    const p = s2.acquire(encoder.encode("abcd"), ac.signal);
    await flushMicrotasks();
    ac.abort();

    await expect(p).rejects.toMatchObject({ code: "canceled" });
    expect(s2.inFlight()).toEqual({ bytes: 0, messages: 0 });
    expect(budget.used()).toEqual({ bytes: 10, messages: 1 });

    s1.close({ reason: "eof" });
    expect(budget.used()).toEqual({ bytes: 0, messages: 0 });
  });

  it("Given a batch with an invalid item, When deliverBatch is called, Then the entire batch is rejected atomically", () => {
    const r = new FlowReceiver({ bytes: 10, messages: 3 });

    expect(() =>
      r.deliverBatch([
        { seq: 1, data: encoder.encode("ab") },
        { seq: 3, data: encoder.encode("cd") },
      ]),
    ).toThrow(FlowStreamError);
    expect(r.received()).toEqual({ bytes: 0, messages: 0 });

    expect(() =>
      r.deliverBatch([
        { seq: 1, data: encoder.encode("123456") },
        { seq: 2, data: encoder.encode("78901") },
      ]),
    ).toThrow(FlowStreamError);
    expect(r.received()).toEqual({ bytes: 0, messages: 0 });

    r.deliverBatch([
      { seq: 1, data: encoder.encode("12345") },
      { seq: 2, data: encoder.encode("67890") },
    ]);
    const drained = r.drain();
    expect(drained.closed).toBe(false);
    expect(
      drained.messages.map((m) => [m.seq, decoder.decode(m.data)]),
    ).toEqual([
      [1, "12345"],
      [2, "67890"],
    ]);
  });

  it("Given a message exceeding the shared budget byte limit, When acquire is called, Then message_too_large is thrown", async () => {
    const budget = new FlowBudget({ bytes: 8, messages: 4 });
    const s = new FlowSender({ bytes: 32, messages: 4 }, budget);
    await expect(s.acquire(new Uint8Array(9))).rejects.toMatchObject({
      code: "message_too_large",
    });
    expect(budget.used()).toEqual({ bytes: 0, messages: 0 });
  });

  it("Given another sender waiting on shared budget, When granted sender coalesces, Then it yields extra slots to the waiting peer", async () => {
    const lim: FlowLimits = { bytes: 20, messages: 4 };
    const budget = new FlowBudget(lim);
    const holder = new FlowSender(lim, budget);
    const s1 = new FlowSender(lim, budget);
    const s2 = new FlowSender(lim, budget);

    await holder.acquireBatch(
      ["a", "b", "c", "d"].map((c) => encoder.encode(c)),
      0,
    );
    expect(budget.used()).toEqual({ bytes: 4, messages: 4 });

    const p1 = s1.acquireBatch(
      ["1", "2", "3"].map((c) => encoder.encode(c)),
      20,
    );
    await flushMicrotasks();
    const p2 = s2.acquireBatch([encoder.encode("x")], 20);
    await flushMicrotasks();

    holder.ack({ bytes: 2, messages: 2 });
    const [b1, b2] = await Promise.all([p1, p2]);
    expect(b1.messages).toHaveLength(1);
    expect(b2.messages).toHaveLength(1);

    holder.close({ reason: "eof" });
    s1.close({ reason: "eof" });
    s2.close({ reason: "eof" });
    expect(budget.used()).toEqual({ bytes: 0, messages: 0 });
  });

  it("Given the shared budget is full, When a sender is closed right after it starts acquiring, Then the acquire ends with closed instead of waiting for others", async () => {
    const lim: FlowLimits = { bytes: 4, messages: 4 };
    const budget = new FlowBudget(lim);
    const holder = new FlowSender(lim, budget);
    await holder.acquire(encoder.encode("full"));

    const sender = new FlowSender(lim, budget);
    let failure: unknown;
    void sender.acquire(encoder.encode("x")).catch((err) => {
      failure = err;
    });
    sender.close({ reason: "canceled" });
    await flushMicrotasks();

    expect(failure).toMatchObject({ code: "closed" });
    holder.close({ reason: "eof" });
    expect(budget.used()).toEqual({ bytes: 0, messages: 0 });
  });
});
