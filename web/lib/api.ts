const SESSION_KEY = "atoms.session";

// crypto.randomUUID 只在安全上下文（https / localhost）可用，
// 用普通 http + IP 访问时会直接抛异常导致整页白屏，这里自己兜底。
function randomId(): string {
  const c = typeof globalThis !== "undefined" ? globalThis.crypto : undefined;
  if (c && typeof c.randomUUID === "function") return c.randomUUID();
  if (c && typeof c.getRandomValues === "function") {
    const bytes = new Uint8Array(16);
    c.getRandomValues(bytes);
    bytes[6] = (bytes[6] & 0x0f) | 0x40;
    bytes[8] = (bytes[8] & 0x3f) | 0x80;
    const hex = Array.from(bytes, (b) => b.toString(16).padStart(2, "0")).join("");
    return `${hex.slice(0, 8)}-${hex.slice(8, 12)}-${hex.slice(12, 16)}-${hex.slice(16, 20)}-${hex.slice(20)}`;
  }
  return `s${Date.now().toString(36)}${Math.random().toString(36).slice(2, 10)}`;
}

export function getSessionId(): string {
  if (typeof window === "undefined") return "";
  // 迁移用：带着 ?session=xxx 打开一次，就把这条匿名会话记到当前域名的 localStorage，
  // 之后直接访问根路径也能看到原来的项目。
  const fromUrl = new URLSearchParams(window.location.search).get("session");
  if (fromUrl && fromUrl.trim()) {
    const trimmed = fromUrl.trim();
    window.localStorage.setItem(SESSION_KEY, trimmed);
    return trimmed;
  }
  let value = window.localStorage.getItem(SESSION_KEY);
  if (!value) {
    value = randomId();
    window.localStorage.setItem(SESSION_KEY, value);
  }
  return value;
}

export async function api<T = any>(path: string, init: RequestInit = {}): Promise<T> {
  const headers = new Headers(init.headers || {});
  headers.set("X-Atoms-Session", getSessionId());
  if (init.body && !headers.has("Content-Type")) headers.set("Content-Type", "application/json");
  const response = await fetch(path, { ...init, headers });
  const payload = await response.json().catch(() => null);
  if (!response.ok || !payload?.ok) {
    throw new Error(payload?.error || payload?.message || `请求失败：${response.status}`);
  }
  return payload as T;
}

export type SSEHandler = (event: string, data: any) => void;

export async function streamSSE(response: Response, handler: SSEHandler): Promise<void> {
  if (!response.ok || !response.body) {
    const payload = await response.json().catch(() => null);
    throw new Error(payload?.error || payload?.message || `请求失败：${response.status}`);
  }
  const reader = response.body.getReader();
  const decoder = new TextDecoder();
  let buffer = "";
  const consume = (chunk: string) => {
    buffer += chunk;
    const blocks = buffer.split("\n\n");
    buffer = blocks.pop() || "";
    for (const block of blocks) {
      let event = "message";
      let data = "";
      for (const line of block.split("\n")) {
        if (line.startsWith("event:")) event = line.slice(6).trim();
        else if (line.startsWith("data:")) data += line.slice(5).trim();
      }
      if (!data) continue;
      try {
        handler(event, JSON.parse(data));
      } catch {
        // ignore malformed event
      }
    }
  };
  while (true) {
    const { done, value } = await reader.read();
    if (done) break;
    consume(decoder.decode(value, { stream: true }));
  }
}

export async function postSSE(path: string, body: any, handler: SSEHandler): Promise<void> {
  const response = await fetch(path, {
    method: "POST",
    headers: { "Content-Type": "application/json", "X-Atoms-Session": getSessionId() },
    body: JSON.stringify(body),
  });
  await streamSSE(response, handler);
}
