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
