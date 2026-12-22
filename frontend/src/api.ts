export class ApiError extends Error {
  constructor(public readonly status: number, message: string, public readonly code?: string, public readonly retryAfterSeconds?: number) {
    super(message);
    this.name = "ApiError";
  }
}

export class SessionChangedError extends Error {
  constructor() {
    super("Аккаунт или сессия изменились");
    this.name = "SessionChangedError";
  }
}

let sessionEpoch = 0;
let expectedAccount: number | undefined;
let sessionRequests = new AbortController();

export function advanceSession(accountId?: number) {
  sessionEpoch++;
  expectedAccount = accountId;
  sessionRequests.abort();
  sessionRequests = new AbortController();
}

// Native image/navigation and EventSource requests cannot set custom headers.
export function accountResourceURL(path: string): string {
  const url = "/api/v1" + path;
  return expectedAccount === undefined ? url :
    url + (path.includes("?") ? "&" : "?") + "account_context=" + expectedAccount;
}

export async function request<T = unknown>(
  path: string,
  method = "GET",
  body?: unknown,
): Promise<T> {
  const epoch = sessionEpoch;
  const signal = sessionRequests.signal;
  const assertCurrent = () => {
    if (epoch !== sessionEpoch) throw new SessionChangedError();
  };
  const binary = typeof Blob !== "undefined" && body instanceof Blob;
  const headers: Record<string, string> = {
    "Content-Type": binary ? (body.type || "application/octet-stream") : "application/json",
    "X-Platform-Request": "1",
  };
  if (expectedAccount !== undefined) headers["X-Platform-Account"] = String(expectedAccount);
  let response: Response;
  try {
    response = await fetch("/api/v1" + path, {
      method,
      headers, signal,
      body: body === undefined ? undefined : binary ? body : JSON.stringify(body),
      credentials: "same-origin",
    });
  } catch {
    assertCurrent();
    throw new ApiError(0, "Нет связи с сервером. Проверьте подключение и запуск API.");
  }
  assertCurrent();
  if (!response.ok) {
    const data = await response.json().catch(() => null);
    assertCurrent();
    if (response.status === 401 && expectedAccount !== undefined && typeof window !== "undefined" &&
        path !== "/login" && !path.startsWith("/auth/"))
      window.dispatchEvent(new CustomEvent("platform-session-expired", { detail: data?.code }));
    const retryHeader = response.headers.get("Retry-After");
    const retry = retryHeader !== null && /^\d+$/.test(retryHeader) ? Number(retryHeader) : undefined;
    const retryAfterSeconds = retry !== undefined && Number.isSafeInteger(retry) && retry > 0 && retry <= 3600 ? retry : undefined;
    let message = typeof data?.error === "string" ? data.error : `Ошибка API: ${response.status}`;
    if ((response.status === 429 || response.status === 503) && retryAfterSeconds !== undefined)
      message += ` Повторите через ${retryAfterSeconds} сек.`;
    throw new ApiError(response.status, message, typeof data?.code === "string" ? data.code : undefined, retryAfterSeconds);
  }
  try {
    const data = await response.json();
    assertCurrent();
    return data;
  } catch (error) {
    assertCurrent();
    throw error;
  }
}
