const SESSION_KEY = "atoms.session";

export function getSessionId(): string {
  if (typeof window === "undefined") return "";
  let value = window.localStorage.getItem(SESSION_KEY);
  if (!value) {
    value = crypto.randomUUID();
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
    throw new Error(payload?.error || `请求失败：${response.status}`);
  }
  return payload as T;
}

export type SSEHandler = (event: string, data: any) => void;

export async function streamSSE(response: Response, handler: SSEHandler): Promise<void> {
  if (!response.ok || !response.body) {
    const payload = await response.json().catch(() => null);
    throw new Error(payload?.error || `请求失败：${response.status}`);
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
