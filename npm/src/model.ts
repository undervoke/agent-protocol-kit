/** Asks which models a harness offers and where it compacts by itself, selects one for a new session or for subagents, and converts targets for that threshold. */
import { call, type CallOptions } from "./rpc.js";
import type { Environment, Surface } from "./session.js";
import type { Condition, Setting } from "./tool.js";

/** A model a harness offers. What the harness does not tell is left out, which never stands for "none", "off" or a default. */
export interface Model {
  /** What the harness takes as a model: `provider/model` for OpenCode and Pi. */
  id: string;
  /**
   * Set on Hermes Agent only, which takes it apart from the ID: several
   * providers can have a model with the same one.
   */
  provider?: string;
  name?: string;
  /**
   * The window that the harness has for the model, in tokens, which need not be
   * the maximum context: what the model can really take. On OpenCode and Pi it
   * is the configured window, which the harness counts against and a setting
   * changes, as those of `compactAt` do. On Claude Code and Codex Desktop it
   * stays what it is without such a setting. Claude Code and Pi also have a
   * number for a model they do not know. See `windows` of the query for Claude
   * Code.
   */
  context_window?: number;
  /**
   * The values the harness takes for this model, by its own names. Empty means
   * that the model takes none, and null that the harness does not tell. On
   * OpenCode they are the variants of the model.
   */
  efforts: string[] | null;
  /** The one of the model itself, which a setting can replace. */
  default_effort?: string;
  /** What the model decides about the paths to MCP tools, for `through`. Only Codex Desktop leaves that to the model. */
  condition?: Condition;
  /** What decides a name that is not in `condition`. */
  needs?: string[];
}

/** The launch to ask for, because its settings and sign-in decide what a harness offers. */
export interface Query extends CallOptions {
  /** Where the session would start, instead of the current directory. */
  dir?: string;
  /** Its environment, instead of that of this process. */
  env?: Environment;
  /** Its options, without one that chooses a session. */
  args?: string[];
  /**
   * The IDs of the models whose window is wanted on Claude Code, which sends
   * about ten requests for each to its provider to tell. The others tell every
   * window without a request, except Antigravity, Grok Build and Hermes Agent,
   * which tell none.
   */
  windows?: string[];
}

/**
 * Asks the harness for its models without changing settings. Except on OpenCode
 * and Hermes Agent, it runs a temporary process that leaves sessions unchanged
 * but can write logs and caches. Claude Code runs no hooks unless `args` has
 * `--settings` of its own. Pi extensions and OpenCode plugins can add
 * models; `--no-extensions` leaves out those of Pi. `running` leaves out the
 * session that this opens on Claude Code and Pi, and `serve` passes its start,
 * also where an earlier APK installed the adapters.
 *
 * On OpenCode, `list` asks the background service for models in `dir`. `env`
 * locates the service. If none runs, `list` starts one with `env` and leaves it
 * running, or throws an error with code `not_running` if the service is disabled.
 * Startup can resume interrupted sessions and make model calls. A running service
 * uses its own settings and sign-ins. Recent changes may take time to appear.
 * `args` is ignored.
 *
 * On Hermes Agent it starts nothing and asks the gateway of the home that `env`
 * names, or throws an error with the code `not_running`. `dir` and `args` do not
 * count there. `signal` is the only time limit, and the gateway can take ten
 * seconds when the endpoint of the default model does not answer.
 */
export function list(surface: Exclude<Surface, "cursor-sdk">, { dir = process.cwd(), env = process.env, args, windows, signal }: Query = {}): Promise<Model[]> {
  return call("model.list", { surface, dir, env, args, windows }, { signal });
}

/**
 * Reads what `Cursor.models.list()` returned. A model can have several windows
 * there; the one of its default variant counts.
 */
export function fromCursor(listed: readonly object[]): Promise<Model[]> {
  return call("model.fromCursor", { listed });
}

/** A new session that is to start with a model. */
export interface Launch extends CallOptions {
  /** Where the session will start, instead of the current directory. */
  dir?: string;
  /** Its environment, instead of that of this process. */
  env?: Environment;
  /**
   * The one from `list`, or at least its ID. With `efforts`, an effort that is
   * not among them is refused, where the harness would start with another effort
   * or even another model.
   */
  model: Pick<Model, "id"> & Partial<Pick<Model, "provider" | "efforts">>;
  /**
   * For Hermes Agent, and counts more than that of `model`. Without either,
   * Hermes Agent finds one with its configuration.
   */
  provider?: string;
  /** One of `efforts`, instead of the default. */
  effort?: string;
  /**
   * For OpenCode and Hermes Agent, where `prepare` creates the session. In
   * Hermes Agent no other session can have it.
   */
  title?: string;
}

/** How to start the session. */
export interface Prepared {
  /**
   * - `ready`: start the harness with `args`.
   * - `refused`: the harness does not offer the selection, and nothing was created.
   * - `leftover`: a session without the selection was created, or may have been.
   *   `session_id` tells which, if it is known.
   * - `unsupported`: APK cannot select for the surface.
   */
  outcome: "ready" | "refused" | "leftover" | "unsupported";
  /** Why the outcome is not `ready`. */
  reason?: string;
  /** The options to start the harness with, after its subcommand if it has one. */
  args?: string[];
  /** Set when `prepare` created the session, which `args` then open. */
  session_id?: string;
  /** What stays without guarantee. */
  limits: string[];
}

/**
 * Selects the model and the effort that a new session starts with. It starts
 * neither the harness nor its background process, and changes no setting.
 * OpenCode and Hermes Agent take no options for both, so there it creates the
 * session in that process. Throws an error with the code `not_running` when that
 * process does not run, or takes no requests yet. After any error nothing was
 * created.
 */
export function prepare(surface: Surface, launch: Launch): Promise<Prepared> {
  const { model, dir = process.cwd(), env = process.env, provider, effort, title, signal } = launch;
  const { id, provider: listed, efforts } = model;
  return call("model.prepare", { surface, model: { id, provider: listed, efforts }, dir, env, provider, effort, title }, { signal });
}

/** One model on the launch described by `list`. */
export interface CompactionQuery extends Omit<Query, "windows"> {
  /** The ID and, for Pi, the context window from `list`. */
  model: Pick<Model, "id" | "context_window">;
  /** Let APK start Claude Code, which contacts the user's provider. It sends no prompt and counts no tokens. */
  allow_provider?: boolean;
}

/**
 * Where a fresh session starts to compact by itself without a target from
 * `compactAt`, in the same tokens as `Compaction.starts`. Returns null when
 * unknown, including when automatic compaction is off.
 *
 * Pi starts one offline process. Extensions named in `args` still run.
 * Claude Code starts one process only with `allow_provider`. A large first
 * turn can raise its threshold. It is unknown with a percentage override, and
 * after about 5 seconds for a model on its default window without a lower one
 * ahead, such as claude-opus-4-6: that may be an answer from too early.
 * Other harnesses return null without starting a process.
 */
export function compactionStart(surface: Surface, query: CompactionQuery): Promise<number | null> {
  const { model: { id, context_window }, dir = process.cwd(), env = process.env, args, allow_provider, signal } = query;
  return call("model.compactionStart", { surface, model: { id, context_window }, dir, env, args, allow_provider }, { signal });
}

/** What a target applies to. */
export interface Scope {
  /** One start of the harness, instead of a setting that stays. */
  launch: boolean;
  /** The `id` of one model, or "" for every model. */
  model: string;
  /** The `provider` of the model, for Hermes Agent only. */
  provider?: string;
}

/**
 * The window that a harness should count against, and how much of it should stay
 * free. The harness should start to compact by itself at
 * `window * (100 - buffer) / 100` tokens.
 *
 * That is no limit: a tool result or a prompt can take the context far beyond it
 * before the harness checks. What the harness keeps beside the summary counts
 * again, so a low target is either missed or met anew with every request.
 */
export interface Target {
  /**
   * The configured window to set, in tokens. APK does not know the maximum
   * context, which is what the model can really take, so the caller has to stay
   * within it. Without one, the windows stay as they are and only the buffer is
   * set: only for every model, where a harness has no window for all of them.
   */
  window?: number;
  /** The percent of the configured window that stays free, a whole number from 1 to 99. */
  buffer: number;
  scope?: Partial<Scope>;
}

/**
 * When a harness compares the context with the target: before each request to
 * the model, also between the tool calls of a turn, or when a turn ended.
 */
export type Checkpoint = "before_request" | "after_turn";

/**
 * A way in which a harness does not follow a target:
 *
 * - `fixed_buffer`: it keeps the same number of tokens free, whatever the buffer.
 * - `latest_start`: it starts earlier than asked, at its latest point.
 * - `earliest_start`: it starts later than asked, at its earliest point, or there
 *   is no plan because the window is below its smallest.
 * - `output_reserved`: it takes the room for an answer off the window first.
 * - `rounded`: it starts a little off the target, because the plan has whole
 *   percents of something else than the window.
 * - `launch_only`: the plan is for one launch instead of a setting that stays.
 *
 * With these there is no plan:
 *
 * - `setting_only`: only a setting that stays can do it.
 * - `every_model_only`: it would count for every model.
 * - `model_only`: it takes a target for one model only.
 * - `no_option`: the harness has no option for the target.
 */
export type Deviation =
  | "fixed_buffer" | "latest_start" | "earliest_start" | "output_reserved" | "rounded" | "launch_only"
  | "setting_only" | "every_model_only" | "model_only" | "no_option";

/** How a surface can meet a target. */
export interface Compaction {
  settings?: Setting[];
  /**
   * Settings that the plan for one model needs too, but that count for every
   * model. Plans with the same buffer have the same ones.
   */
  shared?: Setting[];
  /** Options to launch with. */
  args?: string[];
  /** Variables to launch with. */
  env?: Record<string, string>;
  /**
   * What the values above, except `shared`, apply to: that of the target, or
   * one launch where a surface has no setting that stays.
   */
  scope: Scope;
  /**
   * The number of tokens where compaction starts with them, by what the last
   * answer reports, cached tokens and output included, and the estimate of the
   * harness for what came after it. It is 0 without a plan, and without
   * `window` of the target, because each model then starts by its own window.
   */
  starts: number;
  /** How that differs from the target. Without any, the harness follows it. */
  deviations?: Deviation[];
  checks?: Checkpoint[];
  /** Conditions the caller has to meet. */
  needs?: string[];
  /** What stays without guarantee. */
  limits?: string[];
}

/** Converts a target. It writes and starts nothing. */
export function compactAt(surface: Surface, target: Target): Promise<Compaction> {
  return call("model.compactAt", { surface, target });
}

/** What subagents are to start with. */
export interface SubagentModel {
  /**
   * The one from `list`, or at least its ID. With `efforts`, an effort that is
   * not among them gets a plan without a `mechanism`.
   */
  model: Pick<Model, "id"> & Partial<Pick<Model, "provider" | "efforts" | "default_effort">>;
  /** For Hermes Agent, as in `Launch`. */
  provider?: string;
  /** One of `efforts`, instead of the default. */
  effort?: string;
}

/** How a surface can start subagents with a model. */
export interface SubagentPlan {
  settings?: Setting[];
  /** What makes the harness honor the request. Missing means nothing does, and `limits` tells why. */
  mechanism?: string;
  /** Conditions the caller has to meet. */
  needs?: string[];
  /** What stays without guarantee. */
  limits?: string[];
}

/**
 * Plans the model and the effort of every subagent for which neither the call
 * nor its definition names a model, with settings that stay. It writes and
 * starts nothing. A plan is for all of the selection or has no `mechanism`.
 * Whether a session that is already open follows it is unknown.
 */
export function subagentDefault(surface: Surface, { model, provider, effort }: SubagentModel): Promise<SubagentPlan> {
  const { id, provider: listed, efforts, default_effort } = model;
  return call("model.subagentDefault", { surface, model: { id, provider: listed, efforts, default_effort }, provider, effort });
}
