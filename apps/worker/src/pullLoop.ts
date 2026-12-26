import type { JsMsg } from 'nats';

/** The part of a JetStream consumer the loop needs. */
export interface PullSource {
  next(opts?: { expires?: number }): Promise<JsMsg | null>;
}

export interface PullLoopOptions {
  /** Called at start and again after a failed pull: the consumer may have been recreated. */
  getConsumer: () => Promise<PullSource>;
  concurrency: number;
  shouldStop: () => boolean;
  /** Must settle the message itself (ack/nak/term). */
  handle: (msg: JsMsg) => Promise<void>;
  /** Shared with the caller, which reports its size and awaits it on shutdown. */
  inFlight: Set<Promise<void>>;
  pullExpiresMs?: number;
  retryDelayMs?: number;
  log?: (line: string) => void;
}

const sleep = (ms: number) => new Promise<void>((resolve) => setTimeout(resolve, ms));

/**
 * Pulls exactly one message per free slot and returns once `shouldStop()` is true.
 *
 * A push-style `consume()` buffers messages client-side while every slot is busy. Their ack deadline keeps
 * running while they wait, so they are redelivered to another worker and the same shard runs twice. Here a
 * message is only requested when there is a slot to run it in, so the server never has more unacknowledged
 * messages out to this worker than `concurrency`.
 */
export async function runPullLoop(opts: PullLoopOptions): Promise<void> {
  const log = opts.log ?? ((line: string) => console.warn(line));
  const expires = opts.pullExpiresMs ?? 5000;
  let consumer = await opts.getConsumer();

  while (!opts.shouldStop()) {
    if (opts.inFlight.size >= opts.concurrency) {
      await Promise.race(opts.inFlight);
      continue;
    }
    let msg: JsMsg | null;
    try {
      msg = await consumer.next({ expires });
    } catch (err) {
      if (opts.shouldStop()) break;
      log(`[specwatch-worker] Pull failed, retrying: ${err instanceof Error ? err.message : err}`);
      await sleep(opts.retryDelayMs ?? 2000);
      consumer = await opts.getConsumer().catch(() => consumer);
      continue;
    }
    if (!msg) continue;

    const delivered = msg;
    const task = opts.handle(delivered).catch((err: unknown) => {
      log(`[specwatch-worker] Unexpected error while handling a delivery: ${err instanceof Error ? err.message : err}`);
      try {
        delivered.nak(5000);
      } catch {
        // the message was already settled
      }
    });
    opts.inFlight.add(task);
    void task.finally(() => opts.inFlight.delete(task));
  }
}
