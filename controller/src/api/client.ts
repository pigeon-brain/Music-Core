/** Shared by every Controller package. OS adapters do not reimplement this API. */
export type CoreApiOptions = {
  baseUrl?: string;
  token?: () => string;
  transport?: typeof fetch;
  timeoutMs?: number;
  displayQueueMetadata?: boolean;
};

export class CoreApiError extends Error {
  readonly status: number;
  constructor(message: string, status: number) {
    super(message);
    this.name = "CoreApiError";
    this.status = status;
  }
}

// Current/session mutations can return an entire queue. Non-Core providers use their own transport.
const playbackSnapshot = /^\/playback\/(?:current|sessions\/[^/?]+(?:\/(?:commands|autodj|output\/(?:claim|report|transition)))?)(?:\?|$)/;

export function createCoreApi(options: CoreApiOptions = {}) {
  const base = (options.baseUrl || "").replace(/\/$/, "");
  const transport = options.transport || fetch;
  return async function request<T>(path: string, method = "GET", body?: unknown, requestOptions?: { signal?: AbortSignal }): Promise<T> {
    if (!path.startsWith("/") || path.startsWith("//")) throw new Error("잘못된 Core API 경로입니다.");
    const signal = requestOptions?.signal;
    if (signal?.aborted) throw new DOMException('요청을 취소했습니다.', 'AbortError');
    const token = options.token?.() || "";
    const controller = new AbortController();
    let rejectAbort: (error: Error) => void = () => {};
    const cancelled = new Promise<never>((_, reject) => { rejectAbort = reject; });
    const abort = () => {
      rejectAbort(new DOMException('요청을 취소했습니다.', 'AbortError'));
      controller.abort();
    };
    signal?.addEventListener('abort', abort, {once: true});
    const timeout = setTimeout(() => {
      rejectAbort(new Error('서버 응답 시간이 초과됐습니다. 연결을 확인하세요.'));
      controller.abort();
    }, options.timeoutMs ?? (path.endsWith('/track-level')?35000:path.startsWith('/imports/')?120000:path.startsWith('/source-playlists/')||path.startsWith('/sources')?45000:path==='/discovery/preview'?45000:path.startsWith('/browse/artists/')&&path.endsWith('/resolve')?120000:path.startsWith('/browse/artists/')&&path.endsWith('/info')?25000:12000));
    try {
      return await Promise.race([cancelled, (async () => {
        const requestsQueue = playbackSnapshot.test(path) || method === "POST" && path === "/playback/sessions";
        const query = options.displayQueueMetadata && requestsQueue
          ? `${path.includes("?") ? "&" : "?"}queue_metadata=display` : "";
        const response = await transport(`${base}/api${path}${query}`, {
          method,
          signal: controller.signal,
          redirect: "error",
          headers: {
            ...(token ? { Authorization: `Bearer ${token}` } : {}),
            "X-Music-Core-Request": "controller",
            ...(body !== undefined ? { "Content-Type": "application/json" } : {}),
          },
          body: body !== undefined ? JSON.stringify(body) : undefined,
        });
        const data = await response.json();
        if (!response.ok) {
          const value = data.detail;
          throw new CoreApiError(
            typeof value === "string" ? value
              : Array.isArray(value) ? value.map((v: { msg: string }) => v.msg).join(" / ")
                : "요청을 처리하지 못했습니다.",
            response.status,
          );
        }
        return data as T;
      })()]);
    } finally { clearTimeout(timeout); signal?.removeEventListener('abort', abort); }
  };
}
