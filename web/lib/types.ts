export type Entity = { name: string; fields: string[] };

export type Plan = {
  title: string;
  summary: string;
  entities: Entity[];
  views: string[];
  design: string;
  kind: "data" | "interactive" | string;
  extra?: string;
};

export type Project = {
  id: string;
  title: string;
  currentVersionId: string;
  publishedSlug: string;
  publishedVersionId: string;
  createdAt: string;
  updatedAt: string;
  versionCount: number;
  // 回收站字段：仅 GET /api/projects?trash=1 返回。
  deletedAt?: string;
  daysLeft?: number;
};

export type Version = {
  id: string;
  projectId: string;
  seq: number;
  parentId: string;
  plan: Plan;
  html: string;
  summary: string;
  model: string;
  chars: number;
  lines: number;
  status: string;
  createdAt: string;
};

export type Message = {
  id: string;
  projectId: string;
  role: "user" | "assistant" | string;
  type: "text" | "plan" | "artifact" | "error" | string;
  payload: any;
  createdAt: string;
};

export type Workspace = {
  project: Project;
  versions: Version[];
  messages: Message[];
};

export type Meta = { chars: number; ms: number; model?: string; note?: string; attempts?: number };

// 运行步骤（pending 历史步骤 / SSE step 事件）：lines 为已生成代码行数，
// 老数据可能只回 chars，前端按 chars/40 向下取整折算兜底。
export type RunStep = {
  stage?: string;
  label?: string;
  at?: string;
  done?: boolean;
  chars?: number;
  lines?: number;
};
