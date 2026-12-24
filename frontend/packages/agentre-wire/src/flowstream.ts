/**
 * Transport-neutral flow control, cumulative ack metering, message coalescing,
 * sequence validation, and single-outcome closing.
 *
 * Mirrors Go's `pkg/wire/flowstream` and is verified against the same shared
 * `pkg/wire/flowstream/testdata/scenarios.json` test cases.
 */

export type FlowErrorCode =
  | "closed"
  | "message_too_large"
  | "invalid_ack"
  | "invalid_seq"
  | "seq_gap"
  | "seq_duplicate"
  | "window_exceeded"
  | "canceled";

export class FlowStreamError extends Error {
  readonly code: FlowErrorCode;

  constructor(code: FlowErrorCode, message?: string) {
    super(message ?? `flowstream: ${code}`);
    this.name = "FlowStreamError";
    this.code = code;
  }
}

/** Bounds unacknowledged in-flight volume; `<= 0` disables that axis. */
export interface FlowLimits {
  bytes: number;
  messages: number;
}

/** Cumulative byte and message counts. */
export interface FlowProgress {
  bytes: number;
  messages: number;
}

/** Single terminal state of a stream. */
export interface FlowOutcome {
  reason: string;
  message?: string;
  code?: number;
}

export interface FlowMessage {
  seq: number;
  data: Uint8Array;
}

export interface FlowBatch {
  messages: FlowMessage[];
  bytes: number;
}

interface BudgetWaiter {
  need: FlowProgress;
  done: boolean;
  resolve: () => void;
  reject: (err: FlowStreamError) => void;
  cleanup: () => void;
}

interface BudgetAcquireOptions {
  signal?: AbortSignal;
  onClose?: (cb: () => void) => () => void;
}

function normalizeOutcome(outcome: FlowOutcome): Required<FlowOutcome> {
  return {
    reason: outcome.reason,
    message: outcome.message ?? "",
    code: outcome.code ?? 0,
  };
}

/**
 * Connection-level credit pool shared by multiple `FlowSender`s.
 * Waiters are served in strict FIFO order so a large request cannot be starved
 * by smaller callers; senders only enter the budget queue after acquiring their
 * own per-stream credit, so a stalled stream never holds up other streams.
 */
export class FlowBudget {
  readonly limits: FlowLimits;
  private currentUsed: FlowProgress = { bytes: 0, messages: 0 };
  private readonly waiters: BudgetWaiter[] = [];

  constructor(limits: FlowLimits) {
    this.limits = { bytes: limits.bytes, messages: limits.messages };
  }

  used(): FlowProgress {
    return {
      bytes: this.currentUsed.bytes,
      messages: this.currentUsed.messages,
    };
  }

  normalize(progress: FlowProgress): FlowProgress {
    return {
      bytes: this.limits.bytes > 0 ? progress.bytes : 0,
      messages: this.limits.messages > 0 ? progress.messages : 0,
    };
  }

  private fits(need: FlowProgress): boolean {
    if (
      this.limits.bytes > 0 &&
      this.currentUsed.bytes + need.bytes > this.limits.bytes
    ) {
      return false;
    }
    if (
      this.limits.messages > 0 &&
      this.currentUsed.messages + need.messages > this.limits.messages
    ) {
      return false;
    }
    return true;
  }

  /** @internal */
  acquire(
    need: FlowProgress,
    options: BudgetAcquireOptions = {},
  ): Promise<void> {
    if (need.bytes === 0 && need.messages === 0) {
      return Promise.resolve();
    }
    if (options.signal?.aborted) {
      return Promise.reject(new FlowStreamError("canceled"));
    }
    if (this.waiters.length === 0 && this.fits(need)) {
      this.currentUsed.bytes += need.bytes;
      this.currentUsed.messages += need.messages;
      return Promise.resolve();
    }
    return new Promise<void>((resolve, reject) => {
      const waiter: BudgetWaiter = {
        need,
        done: false,
        resolve,
        reject,
        cleanup: () => {},
      };

      const onAbort = () => {
        this.cancelWaiter(waiter, new FlowStreamError("canceled"));
      };
      const onStreamClose = () => {
        this.cancelWaiter(waiter, new FlowStreamError("closed"));
      };

      const offClose = options.onClose?.(onStreamClose);
      options.signal?.addEventListener("abort", onAbort, { once: true });

      waiter.cleanup = () => {
        offClose?.();
        options.signal?.removeEventListener("abort", onAbort);
      };

      this.waiters.push(waiter);
    });
  }

  /**
   * Non-blocking reservation for coalescing extra messages onto an already-granted
   * batch. Yields whenever another sender is waiting so one stream cannot starve
   * queued peers.
   *
   * @internal
   */
  tryAcquireAdditional(need: FlowProgress): boolean {
    if (need.bytes === 0 && need.messages === 0) {
      return true;
    }
    if (this.waiters.length > 0 || !this.fits(need)) {
      return false;
    }
    this.currentUsed.bytes += need.bytes;
    this.currentUsed.messages += need.messages;
    return true;
  }

  /** @internal */
  release(progress: FlowProgress): void {
    if (progress.bytes === 0 && progress.messages === 0) {
      return;
    }
    this.currentUsed.bytes = Math.max(
      0,
      this.currentUsed.bytes - progress.bytes,
    );
    this.currentUsed.messages = Math.max(
      0,
      this.currentUsed.messages - progress.messages,
    );
    this.grant();
  }

  private cancelWaiter(waiter: BudgetWaiter, err: FlowStreamError): void {
    if (waiter.done) {
      // Grant raced with cancellation: return the reservation so no budget leaks.
      this.release(waiter.need);
      return;
    }
    waiter.done = true;
    waiter.cleanup();
    const index = this.waiters.indexOf(waiter);
    if (index >= 0) {
      this.waiters.splice(index, 1);
    }
    // If waiter was at the head blocking smaller waiters behind it, removing it
    // lets following waiters that now fit proceed immediately.
    this.grant();
    waiter.reject(err);
  }

  private grant(): void {
    let granted = 0;
    while (granted < this.waiters.length) {
      const waiter = this.waiters[granted]!;
      if (waiter.done) {
        granted += 1;
        continue;
      }
      if (!this.fits(waiter.need)) {
        break;
      }
      this.currentUsed.bytes += waiter.need.bytes;
      this.currentUsed.messages += waiter.need.messages;
      waiter.done = true;
      waiter.cleanup();
      waiter.resolve();
      granted += 1;
    }
    if (granted > 0) {
      this.waiters.splice(0, granted);
    }
  }
}

interface StreamCreditWaiter {
  need: FlowProgress;
  done: boolean;
  resolve: () => void;
  reject: (err: FlowStreamError) => void;
  cleanup: () => void;
}

/**
 * Meters outbound messages for a single stream under per-stream `FlowLimits`
 * and an optional shared connection `FlowBudget`.
 */
export class FlowSender {
  readonly limits: FlowLimits;
  private readonly budget: FlowBudget | undefined;

  private currentSent: FlowProgress = { bytes: 0, messages: 0 };
  private currentAcked: FlowProgress = { bytes: 0, messages: 0 };
  private reserved: FlowProgress = { bytes: 0, messages: 0 };
  private budgetHeld: FlowProgress = { bytes: 0, messages: 0 };
  private nextSeq = 0;
  private closed = false;
  private terminalOutcome: Required<FlowOutcome> | undefined;

  private readonly creditWaiters: StreamCreditWaiter[] = [];
  private readonly closeListeners = new Set<() => void>();

  constructor(limits: FlowLimits, budget?: FlowBudget) {
    this.limits = { bytes: limits.bytes, messages: limits.messages };
    this.budget = budget;
  }

  private streamFits(need: FlowProgress): boolean {
    const inFlightBytes =
      this.currentSent.bytes - this.currentAcked.bytes + this.reserved.bytes;
    if (
      this.limits.bytes > 0 &&
      inFlightBytes + need.bytes > this.limits.bytes
    ) {
      return false;
    }
    const inFlightMsgs =
      this.currentSent.messages -
      this.currentAcked.messages +
      this.reserved.messages;
    if (
      this.limits.messages > 0 &&
      inFlightMsgs + need.messages > this.limits.messages
    ) {
      return false;
    }
    return true;
  }

  private addCloseListener(cb: () => void): () => void {
    this.closeListeners.add(cb);
    return () => {
      this.closeListeners.delete(cb);
    };
  }

  private waitForStreamCredit(
    need: FlowProgress,
    signal?: AbortSignal,
  ): Promise<void> {
    if (this.closed) {
      return Promise.reject(new FlowStreamError("closed"));
    }
    if (signal?.aborted) {
      return Promise.reject(new FlowStreamError("canceled"));
    }
    if (this.creditWaiters.length === 0 && this.streamFits(need)) {
      this.reserved.bytes += need.bytes;
      this.reserved.messages += need.messages;
      return Promise.resolve();
    }
    return new Promise<void>((resolve, reject) => {
      const waiter: StreamCreditWaiter = {
        need,
        done: false,
        resolve,
        reject,
        cleanup: () => {},
      };
      const onAbort = () => {
        if (waiter.done) return;
        waiter.done = true;
        waiter.cleanup();
        const index = this.creditWaiters.indexOf(waiter);
        if (index >= 0) this.creditWaiters.splice(index, 1);
        this.grantStreamCredit();
        reject(new FlowStreamError("canceled"));
      };
      signal?.addEventListener("abort", onAbort, { once: true });
      waiter.cleanup = () => {
        signal?.removeEventListener("abort", onAbort);
      };
      this.creditWaiters.push(waiter);
    });
  }

  private grantStreamCredit(): void {
    let granted = 0;
    while (granted < this.creditWaiters.length) {
      const waiter = this.creditWaiters[granted]!;
      if (waiter.done) {
        granted += 1;
        continue;
      }
      if (!this.streamFits(waiter.need)) {
        break;
      }
      this.reserved.bytes += waiter.need.bytes;
      this.reserved.messages += waiter.need.messages;
      waiter.done = true;
      waiter.cleanup();
      waiter.resolve();
      granted += 1;
    }
    if (granted > 0) {
      this.creditWaiters.splice(0, granted);
    }
  }

  async acquire(
    payload: Uint8Array,
    signal?: AbortSignal,
  ): Promise<FlowMessage> {
    const batch = await this.acquireBatch([payload], 0, signal);
    return batch.messages[0]!;
  }

  async acquireBatch(
    payloads: readonly Uint8Array[],
    maxBatchBytes = 0,
    signal?: AbortSignal,
  ): Promise<FlowBatch> {
    if (payloads.length === 0) {
      if (this.closed) {
        throw new FlowStreamError("closed");
      }
      return { messages: [], bytes: 0 };
    }
    if (this.closed) {
      throw new FlowStreamError("closed");
    }

    const firstBytes = payloads[0]!.byteLength;
    if (this.limits.bytes > 0 && firstBytes > this.limits.bytes) {
      throw new FlowStreamError("message_too_large");
    }
    if (
      this.budget &&
      this.budget.limits.bytes > 0 &&
      firstBytes > this.budget.limits.bytes
    ) {
      throw new FlowStreamError("message_too_large");
    }

    const firstNeed: FlowProgress = { bytes: firstBytes, messages: 1 };
    await this.waitForStreamCredit(firstNeed, signal);

    let budgetFirst: FlowProgress = { bytes: 0, messages: 0 };
    if (this.budget) {
      budgetFirst = this.budget.normalize(firstNeed);
      try {
        // Closed while the credit was being handed over: the close listener would come too late.
        if (this.closed) {
          throw new FlowStreamError("closed");
        }
        await this.budget.acquire(budgetFirst, {
          signal,
          onClose: (cb) => this.addCloseListener(cb),
        });
      } catch (err) {
        this.reserved.bytes -= firstNeed.bytes;
        this.reserved.messages -= firstNeed.messages;
        this.grantStreamCredit();
        throw err;
      }
    }

    if (this.closed) {
      this.reserved.bytes -= firstNeed.bytes;
      this.reserved.messages -= firstNeed.messages;
      if (this.budget) {
        this.budget.release(budgetFirst);
      }
      throw new FlowStreamError("closed");
    }

    this.reserved.bytes -= firstNeed.bytes;
    this.reserved.messages -= firstNeed.messages;
    this.currentSent.bytes += firstNeed.bytes;
    this.currentSent.messages += firstNeed.messages;
    this.budgetHeld.bytes += budgetFirst.bytes;
    this.budgetHeld.messages += budgetFirst.messages;

    let batchBytes = firstBytes;
    let count = 1;
    for (let i = 1; i < payloads.length; i += 1) {
      const nextBytes = payloads[i]!.byteLength;
      if (maxBatchBytes > 0 && batchBytes + nextBytes > maxBatchBytes) {
        break;
      }
      const nextNeed: FlowProgress = { bytes: nextBytes, messages: 1 };
      if (!this.streamFits(nextNeed)) {
        break;
      }
      let budgetNext: FlowProgress = { bytes: 0, messages: 0 };
      if (this.budget) {
        budgetNext = this.budget.normalize(nextNeed);
        if (!this.budget.tryAcquireAdditional(budgetNext)) {
          break;
        }
      }
      this.currentSent.bytes += nextNeed.bytes;
      this.currentSent.messages += nextNeed.messages;
      this.budgetHeld.bytes += budgetNext.bytes;
      this.budgetHeld.messages += budgetNext.messages;
      batchBytes += nextBytes;
      count += 1;
    }

    const messages: FlowMessage[] = new Array(count);
    for (let i = 0; i < count; i += 1) {
      this.nextSeq += 1;
      messages[i] = { seq: this.nextSeq, data: payloads[i]! };
    }
    return { messages, bytes: batchBytes };
  }

  ack(consumed: FlowProgress): void {
    if (consumed.bytes < 0 || consumed.messages < 0) {
      throw new FlowStreamError("invalid_ack");
    }
    if (this.closed) {
      return;
    }

    const nextBytes = clampAck(
      consumed.bytes,
      this.currentAcked.bytes,
      this.currentSent.bytes,
    );
    const nextMessages = clampAck(
      consumed.messages,
      this.currentAcked.messages,
      this.currentSent.messages,
    );

    const delta: FlowProgress = {
      bytes: nextBytes - this.currentAcked.bytes,
      messages: nextMessages - this.currentAcked.messages,
    };
    if (delta.bytes === 0 && delta.messages === 0) {
      return;
    }

    this.currentAcked.bytes = nextBytes;
    this.currentAcked.messages = nextMessages;

    let budgetRelease: FlowProgress = { bytes: 0, messages: 0 };
    if (this.budget) {
      budgetRelease = this.budget.normalize(delta);
      budgetRelease.bytes = Math.min(
        budgetRelease.bytes,
        this.budgetHeld.bytes,
      );
      budgetRelease.messages = Math.min(
        budgetRelease.messages,
        this.budgetHeld.messages,
      );
      this.budgetHeld.bytes -= budgetRelease.bytes;
      this.budgetHeld.messages -= budgetRelease.messages;
    }

    this.grantStreamCredit();
    if (this.budget) {
      this.budget.release(budgetRelease);
    }
  }

  close(outcome: FlowOutcome): boolean {
    if (this.closed) {
      return false;
    }
    this.closed = true;
    this.terminalOutcome = normalizeOutcome(outcome);
    const held = {
      bytes: this.budgetHeld.bytes,
      messages: this.budgetHeld.messages,
    };
    this.budgetHeld = { bytes: 0, messages: 0 };

    const waiters = this.creditWaiters.splice(0, this.creditWaiters.length);
    for (const waiter of waiters) {
      if (waiter.done) continue;
      waiter.done = true;
      waiter.cleanup();
      waiter.reject(new FlowStreamError("closed"));
    }

    for (const cb of [...this.closeListeners]) {
      cb();
    }
    this.closeListeners.clear();

    if (this.budget) {
      this.budget.release(held);
    }
    return true;
  }

  isClosed(): boolean {
    return this.closed;
  }

  outcome(): Required<FlowOutcome> | undefined {
    return this.terminalOutcome ? { ...this.terminalOutcome } : undefined;
  }

  sent(): FlowProgress {
    return {
      bytes: this.currentSent.bytes,
      messages: this.currentSent.messages,
    };
  }

  acked(): FlowProgress {
    return {
      bytes: this.currentAcked.bytes,
      messages: this.currentAcked.messages,
    };
  }

  inFlight(): FlowProgress {
    return {
      bytes: this.currentSent.bytes - this.currentAcked.bytes,
      messages: this.currentSent.messages - this.currentAcked.messages,
    };
  }
}

interface TakeWaiter {
  done: boolean;
  resolve: (msg: FlowMessage) => void;
  reject: (err: FlowStreamError) => void;
  cleanup: () => void;
}

/**
 * Validates contiguous 1-based inbound sequence numbers, enforces unacknowledged
 * window limits, queues messages for the consumer, and emits cumulative acks
 * only after the consumer has taken the data.
 */
export class FlowReceiver {
  readonly limits: FlowLimits;

  private lastSeq = 0;
  private currentReceived: FlowProgress = { bytes: 0, messages: 0 };
  private currentConsumed: FlowProgress = { bytes: 0, messages: 0 };
  private currentAcked: FlowProgress = { bytes: 0, messages: 0 };
  private queue: FlowMessage[] = [];
  private closed = false;
  private terminalOutcome: Required<FlowOutcome> | undefined;
  private readonly takeWaiters: TakeWaiter[] = [];

  constructor(limits: FlowLimits) {
    this.limits = { bytes: limits.bytes, messages: limits.messages };
  }

  private validateNext(
    seq: number,
    size: number,
    curLastSeq: number,
    curReceived: FlowProgress,
  ): void {
    if (!Number.isInteger(seq) || seq <= 0) {
      throw new FlowStreamError("invalid_seq");
    }
    const expected = curLastSeq + 1;
    if (seq < expected) {
      throw new FlowStreamError("seq_duplicate");
    }
    if (seq > expected) {
      throw new FlowStreamError("seq_gap");
    }
    if (
      this.limits.bytes > 0 &&
      curReceived.bytes - this.currentAcked.bytes + size > this.limits.bytes
    ) {
      throw new FlowStreamError("window_exceeded");
    }
    if (
      this.limits.messages > 0 &&
      curReceived.messages - this.currentAcked.messages + 1 >
        this.limits.messages
    ) {
      throw new FlowStreamError("window_exceeded");
    }
  }

  deliver(seq: number, data: Uint8Array): void {
    if (this.closed) {
      throw new FlowStreamError("closed");
    }
    const size = data.byteLength;
    this.validateNext(seq, size, this.lastSeq, this.currentReceived);
    this.lastSeq = seq;
    this.currentReceived.bytes += size;
    this.currentReceived.messages += 1;
    this.queue.push({ seq, data });
    this.wakeTakeWaiters();
  }

  deliverBatch(messages: readonly FlowMessage[]): void {
    if (this.closed) {
      throw new FlowStreamError("closed");
    }
    if (messages.length === 0) {
      return;
    }
    let curLastSeq = this.lastSeq;
    const curReceived: FlowProgress = {
      bytes: this.currentReceived.bytes,
      messages: this.currentReceived.messages,
    };
    for (const msg of messages) {
      const size = msg.data.byteLength;
      this.validateNext(msg.seq, size, curLastSeq, curReceived);
      curLastSeq = msg.seq;
      curReceived.bytes += size;
      curReceived.messages += 1;
    }
    this.lastSeq = curLastSeq;
    this.currentReceived = curReceived;
    for (const msg of messages) {
      this.queue.push(msg);
    }
    this.wakeTakeWaiters();
  }

  tryTake(): FlowMessage | undefined {
    if (this.queue.length === 0) {
      return undefined;
    }
    const msg = this.queue.shift()!;
    this.currentConsumed.bytes += msg.data.byteLength;
    this.currentConsumed.messages += 1;
    return msg;
  }

  take(signal?: AbortSignal): Promise<FlowMessage> {
    const immediate = this.tryTake();
    if (immediate !== undefined) {
      return Promise.resolve(immediate);
    }
    if (this.closed) {
      return Promise.reject(new FlowStreamError("closed"));
    }
    if (signal?.aborted) {
      return Promise.reject(new FlowStreamError("canceled"));
    }
    return new Promise<FlowMessage>((resolve, reject) => {
      const waiter: TakeWaiter = {
        done: false,
        resolve,
        reject,
        cleanup: () => {},
      };
      const onAbort = () => {
        if (waiter.done) return;
        waiter.done = true;
        waiter.cleanup();
        const index = this.takeWaiters.indexOf(waiter);
        if (index >= 0) this.takeWaiters.splice(index, 1);
        reject(new FlowStreamError("canceled"));
      };
      signal?.addEventListener("abort", onAbort, { once: true });
      waiter.cleanup = () => {
        signal?.removeEventListener("abort", onAbort);
      };
      this.takeWaiters.push(waiter);
    });
  }

  drain(): { messages: FlowMessage[]; closed: boolean } {
    const messages = this.queue;
    this.queue = [];
    for (const msg of messages) {
      this.currentConsumed.bytes += msg.data.byteLength;
      this.currentConsumed.messages += 1;
    }
    return { messages, closed: this.closed };
  }

  ack(): { progress: FlowProgress; ok: boolean } {
    return this.ackIf({ bytes: 0, messages: 0 });
  }

  ackIf(threshold: FlowProgress): { progress: FlowProgress; ok: boolean } {
    const deltaBytes = this.currentConsumed.bytes - this.currentAcked.bytes;
    const deltaMessages =
      this.currentConsumed.messages - this.currentAcked.messages;
    if (deltaBytes === 0 && deltaMessages === 0) {
      return {
        progress: {
          bytes: this.currentAcked.bytes,
          messages: this.currentAcked.messages,
        },
        ok: false,
      };
    }
    if (threshold.bytes > 0 || threshold.messages > 0) {
      const byteHit = threshold.bytes > 0 && deltaBytes >= threshold.bytes;
      const msgHit =
        threshold.messages > 0 && deltaMessages >= threshold.messages;
      if (!byteHit && !msgHit) {
        return {
          progress: {
            bytes: this.currentAcked.bytes,
            messages: this.currentAcked.messages,
          },
          ok: false,
        };
      }
    }
    this.currentAcked = {
      bytes: this.currentConsumed.bytes,
      messages: this.currentConsumed.messages,
    };
    return {
      progress: {
        bytes: this.currentAcked.bytes,
        messages: this.currentAcked.messages,
      },
      ok: true,
    };
  }

  close(outcome: FlowOutcome): boolean {
    if (this.closed) {
      return false;
    }
    this.closed = true;
    this.terminalOutcome = normalizeOutcome(outcome);
    this.wakeTakeWaiters();
    return true;
  }

  isClosed(): boolean {
    return this.closed;
  }

  hasPending(): boolean {
    return this.queue.length > 0;
  }

  outcome(): Required<FlowOutcome> | undefined {
    return this.terminalOutcome ? { ...this.terminalOutcome } : undefined;
  }

  received(): FlowProgress {
    return {
      bytes: this.currentReceived.bytes,
      messages: this.currentReceived.messages,
    };
  }

  consumed(): FlowProgress {
    return {
      bytes: this.currentConsumed.bytes,
      messages: this.currentConsumed.messages,
    };
  }

  acked(): FlowProgress {
    return {
      bytes: this.currentAcked.bytes,
      messages: this.currentAcked.messages,
    };
  }

  private wakeTakeWaiters(): void {
    while (this.takeWaiters.length > 0 && this.queue.length > 0) {
      const waiter = this.takeWaiters.shift()!;
      if (waiter.done) continue;
      const msg = this.tryTake();
      if (msg === undefined) break;
      waiter.done = true;
      waiter.cleanup();
      waiter.resolve(msg);
    }
    if (this.closed && this.queue.length === 0) {
      const waiters = this.takeWaiters.splice(0, this.takeWaiters.length);
      for (const waiter of waiters) {
        if (waiter.done) continue;
        waiter.done = true;
        waiter.cleanup();
        waiter.reject(new FlowStreamError("closed"));
      }
    }
  }
}

function clampAck(consumed: number, acked: number, sent: number): number {
  let next = acked;
  if (consumed > next) next = consumed;
  if (next > sent) next = sent;
  return next;
}
