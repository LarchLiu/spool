export type DelegationPreferences = {
  auto_delegate: boolean;
  auto_send: boolean;
  parent_review: boolean;
  include_remote: boolean;
};

export const defaultDelegationPreferences: DelegationPreferences = {
  auto_delegate: false,
  auto_send: false,
  parent_review: false,
  include_remote: false,
};

export type DelegationPreferencesState = {
  supported: boolean;
  loading: boolean;
  saving: boolean;
  preferences?: DelegationPreferences;
  error: string;
};

type Request = (
  path: string,
  body?: unknown,
  signal?: AbortSignal,
) => Promise<unknown>;

export function parseDelegationPreferences(
  value: unknown,
): DelegationPreferences {
  if (!value || typeof value !== "object")
    throw new Error("Invalid delegation preferences");
  const result = { ...defaultDelegationPreferences };
  for (const key of Object.keys(result) as (keyof DelegationPreferences)[]) {
    const field = (value as Record<string, unknown>)[key];
    if (typeof field !== "boolean")
      throw new Error("Invalid delegation preferences");
    result[key] = field;
  }
  return result;
}

/** Server/user-scoped, transactional state; never persisted in local UI preferences. */
export class DelegationPreferencesClient {
  private state: DelegationPreferencesState = {
    supported: false,
    loading: false,
    saving: false,
    error: "",
  };
  private listeners = new Set<() => void>();
  private controller = new AbortController();

  constructor(
    private request: Request,
    private invalidResponse: string | (() => string),
  ) {}

  snapshot = () => this.state;
  subscribe = (listener: () => void) => {
    this.listeners.add(listener);
    return () => {
      this.listeners.delete(listener);
    };
  };

  private update(state: DelegationPreferencesState) {
    this.state = state;
    for (const listener of this.listeners) listener();
  }

  private invalidMessage() {
    return typeof this.invalidResponse === "function"
      ? this.invalidResponse()
      : this.invalidResponse;
  }

  clearPreferences() {
    if (this.state.preferences === undefined) return;
    this.update({ ...this.state, preferences: undefined });
  }

  reset(supported = false) {
    this.controller.abort();
    this.controller = new AbortController();
    this.update({ supported, loading: false, saving: false, error: "" });
  }

  async load() {
    if (!this.state.supported || this.state.loading || this.state.saving)
      return;
    const signal = this.controller.signal;
    this.update({ ...this.state, loading: true, error: "" });
    try {
      const response = await this.request(
        "/delegation-preferences",
        undefined,
        signal,
      );
      if (signal.aborted) return;
      let preferences: DelegationPreferences;
      try {
        preferences = parseDelegationPreferences(response);
      } catch {
        throw new Error(this.invalidMessage());
      }
      this.update({ ...this.state, preferences, loading: false });
    } catch (error) {
      if (!signal.aborted)
        this.update({
          ...this.state,
          loading: false,
          error: this.message(error),
        });
    }
  }

  async save(change: Partial<DelegationPreferences>) {
    if (
      !this.state.supported ||
      !this.state.preferences ||
      this.state.loading ||
      this.state.saving
    )
      return;
    const signal = this.controller.signal;
    // 只发送本次明确修改的字段，其他缓存选项可能已被另一台设备修改。
    // 此接口已通过能力协商；关闭时仍须发送 false，以清除已保存的设置。
    const patch = { ...change };
    this.update({ ...this.state, saving: true, error: "" });
    try {
      const response = await this.request(
        "/delegation-preferences",
        patch,
        signal,
      );
      if (signal.aborted) return;
      let preferences: DelegationPreferences;
      try {
        preferences = parseDelegationPreferences(response);
      } catch {
        throw new Error(this.invalidMessage());
      }
      this.update({ ...this.state, preferences, saving: false });
    } catch (error) {
      if (!signal.aborted)
        this.update({
          ...this.state,
          saving: false,
          error: this.message(error),
        });
    }
  }

  private message(error: unknown) {
    return error instanceof Error ? error.message : this.invalidMessage();
  }
}
