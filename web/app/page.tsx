"use client";

import { useCallback, useEffect, useMemo, useRef, useState, type KeyboardEvent as ReactKeyboardEvent } from "react";
import { api, getSessionId, postSSE, streamSSE } from "@/lib/api";
import { injectPreview } from "@/lib/preview";
import type { Entity, Message, Plan, Project, RunStep, Version, Workspace } from "@/lib/types";

type Phase = "idle" | "planning" | "confirm" | "generating" | "review" | "applying" | "done" | "error";
type Step = { label: string; stage?: string; done?: boolean; lines?: number };
// pending 接口里的历史步骤：at 为 RFC3339 字符串；done 由后端标注，缺省按「最后一条进行中」推断。
type PendingStep = RunStep;
type DiffLine = { type: string; text: string };
type DiffHunk = { oldStart: number; newStart: number; lines: DiffLine[] };
type IntentInfo = {
  kind: string;
  action?: string;
  label?: string;
  skill?: string;
  skillName?: string;
  tools?: string[];
  slots?: Record<string, string>;
  confidence?: number;
  reason?: string;
  hint?: string;
  examples?: string[];
};
type ToolInfo = { name: string; ok?: boolean; ms?: number; data?: any; text?: string };

const INTENT_LABEL: Record<string, string> = {
  new_app: "新建应用",
  modify_app: "增量修改",
  tool_call: "直接调工具",
  ask: "提问",
  clarify: "需要补充",
};

// 优先取 lines；老步骤只回 chars 时按 chars/40 向下取整折算；都没有则为 0（不显示数字）。
function linesOf(entry: { lines?: number; chars?: number } | undefined): number {
  if (!entry) return 0;
  if (typeof entry.lines === "number" && entry.lines > 0) return Math.floor(entry.lines);
  if (typeof entry.chars === "number" && entry.chars > 0) return Math.floor(entry.chars / 40);
  return 0;
}

function describeTool(name: string, data: any): string {
  if (!data) return "工具已执行";
  if (name === "now" && data.human) return `现在是 ${data.human}（${data.weekday}，${data.timezone}）。`;
  if (name === "calc" && data.value !== undefined) return `${data.expression} = ${data.value}`;
  if (name === "uuid" && data.id) return `生成的 id：${data.id}`;
  if (name === "rand_int" && data.value !== undefined) return `随机数：${data.value}`;
  if (name === "text_stats") return `字符 ${data.chars} 个，去空白 ${data.noSpace} 个，行 ${data.lines}。`;
  return JSON.stringify(data);
}

const TEMPLATES = [
  {
    title: "客户跟进台账",
    desc: "负责人、阶段、金额、下次跟进",
    requirement:
      "做一个客户跟进台账，字段有客户名称、阶段、负责人、预计金额、下次跟进时间；支持搜索和按阶段筛选。",
  },
  {
    title: "个人待办清单",
    desc: "新增、勾选完成、按状态过滤",
    requirement:
      "做一个个人待办清单，可以新增待办、勾选完成、删除；支持按全部、未完成、已完成过滤。",
  },
  {
    title: "周末开销记账",
    desc: "记一笔、看总额、按分类统计",
    requirement:
      "做一个周末开销记账应用，可以记录金额、分类、备注和日期；顶部显示总支出，支持按分类查看。",
  },
  {
    title: "俄罗斯方块",
    desc: "七种方块、消行计分、逐级加速、最高分排行",
    requirement:
      "做一个经典俄罗斯方块游戏：键盘方向键控制，手机触屏也能玩；七种方块都可以旋转；消行计分，分数越高下落速度越快；游戏结束后可以填昵称，进入最高分排行榜。",
  },
  {
    title: "销售数据看板",
    desc: "指标卡、SVG 图表、明细表筛选排序",
    requirement:
      "做一个销售数据看板：顶部四个指标卡（本月销售额、订单数、客单价、完成率），中间用 SVG 画月度趋势折线图和分类占比柱状图，下面是订单明细表，支持按时间范围筛选、按金额排序、按关键词搜索。",
  },
  {
    title: "在线画板",
    desc: "Canvas 绘制、撤销重做、导出 PNG",
    requirement:
      "做一个在线画板：Canvas 自由绘制，可以选画笔颜色和粗细，支持橡皮擦、撤销和重做、一键清空，能把画布导出成 PNG 下载，手机触屏也要能画。",
  },
];

const STAGE_LABEL: Record<string, string> = {
  plan: "拆解需求，生成方案",
  generate: "写代码",
  validate: "校验与保存",
  done: "完成",
};

function clonePlan(plan: Plan): Plan {
  return {
    ...plan,
    entities: (plan.entities || []).map((entity) => ({
      name: entity.name,
      fields: [...(entity.fields || [])],
    })),
    views: [...(plan.views || [])],
  };
}

function formatDate(value: string): string {
  if (!value) return "";
  const date = new Date(value);
  if (Number.isNaN(date.getTime())) return "";
  return date.toLocaleDateString("zh-CN", { month: "2-digit", day: "2-digit" });
}

function versionLabel(version: Version): string {
  return `v${version.seq}`;
}

function messageText(message: Message): string {
  const payload = message.payload;
  if (typeof payload === "string") return payload;
  if (payload?.text) return payload.text;
  if (payload?.message) return payload.message;
  return "";
}

function PlanSummary({ plan }: { plan: Plan }) {
  return (
    <div className="message-bubble" style={{ maxWidth: "100%" }}>
      <div style={{ display: "flex", alignItems: "center", gap: 8, marginBottom: 7 }}>
        <span className="chip good">{plan.kind === "data" ? "数据应用" : "交互应用"}</span>
        <strong style={{ color: "var(--text)", fontSize: 12 }}>{plan.title}</strong>
      </div>
      <div style={{ color: "var(--muted)", lineHeight: 1.75 }}>
        {plan.summary}
        {plan.entities?.length ? (
          <div style={{ marginTop: 6, color: "var(--dim)" }}>
            {plan.entities.map((entity) => `${entity.name}：${entity.fields.join("、")}`).join("；")}
          </div>
        ) : null}
      </div>
    </div>
  );
}

function PlanEditor({
  plan,
  onChange,
  onConfirm,
  onRegenerate,
  disabled,
}: {
  plan: Plan;
  onChange: (plan: Plan) => void;
  onConfirm: () => void;
  onRegenerate: () => void;
  disabled: boolean;
}) {
  const set = (patch: Partial<Plan>) => onChange({ ...plan, ...patch });
  const setEntity = (index: number, patch: Partial<Entity>) => {
    const entities = plan.entities.map((entity, i) => (i === index ? { ...entity, ...patch } : entity));
    onChange({ ...plan, entities });
  };
  const addEntity = () => {
    onChange({ ...plan, entities: [...(plan.entities || []), { name: "新实体", fields: ["名称"] }] });
  };
  const removeEntity = (index: number) => {
    onChange({ ...plan, entities: (plan.entities || []).filter((_, i) => i !== index) });
  };
  const kindValue = plan.kind === "data" ? "data" : "interactive";
  // 切换落库方式：切到带数据表时，没有实体就给一个默认主数据，允许改集合名和字段。
  const switchKind = (kind: string) => {
    if (kind === "data") {
      const entities =
        plan.entities && plan.entities.length > 0
          ? plan.entities
          : [{ name: "items", fields: ["名称", "备注"] }];
      onChange({ ...plan, kind, entities });
    } else {
      onChange({ ...plan, kind });
    }
  };

  return (
    <div className="plan-card">
      <div className="plan-head">
        <span className="plan-icon">方</span>
        <span className="plan-head-title">方案确认</span>
        <span className="plan-hint">确认后调用模型写代码</span>
      </div>
      <div className="plan-fields">
        <div className="field">
          <label className="field-label">应用名称</label>
          <input value={plan.title} onChange={(event) => set({ title: event.target.value })} />
        </div>
        <div className="field">
          <label className="field-label">一句话说明</label>
          <textarea value={plan.summary} onChange={(event) => set({ summary: event.target.value })} />
        </div>
        <div className="field">
          <label className="field-label">附加信息</label>
          <textarea
            value={plan.extra || ""}
            placeholder="结构化字段装不下的要求写这里，模型会照着做"
            onChange={(event) => set({ extra: event.target.value })}
          />
        </div>
        <div className="field">
          <label className="field-label">落库方式</label>
          <select value={kindValue} onChange={(event) => switchKind(event.target.value)}>
            <option value="interactive">纯前端交互（不落库）</option>
            <option value="data">带数据表（落库）</option>
          </select>
          <div style={{ fontSize: 10.5, color: "var(--dim)", lineHeight: 1.6 }}>
            {kindValue === "data"
              ? "数据存在服务端 Postgres：刷新页面、重启服务、打开发布页都读同一份。"
              : "纯前端交互，状态只在当前页面内存里，刷新后不保留。"}
          </div>
        </div>
        {kindValue === "data" ? (
          <div className="field">
            <div className="entity-head">
              <span className="field-label">数据表与字段</span>
              <button className="mini-btn" onClick={addEntity} type="button">
                + 表
              </button>
            </div>
            <div style={{ display: "grid", gap: 7 }}>
              {(plan.entities || []).map((entity, index) => (
                <div className="entity-block" key={`${entity.name}-${index}`}>
                  <div className="entity-head">
                    <input
                      aria-label="实体名称"
                      value={entity.name}
                      onChange={(event) => setEntity(index, { name: event.target.value })}
                      style={{
                        flex: 1,
                        border: "1px solid var(--line)",
                        background: "rgba(8,9,13,0.55)",
                        borderRadius: 7,
                        padding: "6px 8px",
                        fontSize: 11.5,
                      }}
                    />
                    <button className="mini-btn" type="button" onClick={() => removeEntity(index)}>
                      删除
                    </button>
                  </div>
                  <input
                    aria-label="字段列表"
                    value={entity.fields.join("、")}
                    onChange={(event) =>
                      setEntity(index, {
                        fields: event.target.value
                          .split(/[、,，\s]+/)
                          .map((field) => field.trim())
                          .filter(Boolean),
                      })
                    }
                    style={{
                      width: "100%",
                      border: "1px solid var(--line)",
                      background: "rgba(8,9,13,0.55)",
                      borderRadius: 7,
                      padding: "6px 8px",
                      fontSize: 11.5,
                    }}
                  />
                </div>
              ))}
            </div>
          </div>
        ) : null}
        <div className="field-row">
          <div className="field">
            <label className="field-label">页面 / 视图</label>
            <input
              value={(plan.views || []).join("、")}
              onChange={(event) =>
                set({
                  views: event.target.value
                    .split(/[、,，\s]+/)
                    .map((view) => view.trim())
                    .filter(Boolean),
                })
              }
            />
          </div>
          <div className="field">
            <label className="field-label">设计基调</label>
            <textarea rows={2} value={plan.design} onChange={(event) => set({ design: event.target.value })} />
          </div>
        </div>
      </div>
      <div className="plan-actions">
        <button className="solid-btn" onClick={onConfirm} disabled={disabled}>
          确认方案，开始生成
        </button>
        <button className="ghost-btn" onClick={onRegenerate} disabled={disabled} type="button">
          重新描述
        </button>
      </div>
    </div>
  );
}

function DiffCard({
  hunks,
  mode,
  note,
  rounds,
  baseSeq,
  onApply,
  onDiscard,
  disabled,
}: {
  hunks: DiffHunk[];
  mode: string;
  note: string;
  rounds: number;
  baseSeq: number;
  onApply: () => void;
  onDiscard: () => void;
  disabled: boolean;
}) {
  const added = hunks.reduce((sum, hunk) => sum + hunk.lines.filter((line) => line.type === "+").length, 0);
  const removed = hunks.reduce((sum, hunk) => sum + hunk.lines.filter((line) => line.type === "-").length, 0);
  const shown = hunks.slice(0, 16);
  const baseSeqNum = baseSeq > 0 ? baseSeq : 1;
  return (
    <div className="diff-card">
      <div className="plan-head">
        <span className="plan-icon">±</span>
        <span className="plan-head-title">这次改了什么</span>
        <span className="plan-hint">
          {mode === "patch" ? `补丁块 · ${hunks.length} 处` : `整体重写 · ${hunks.length} 处差异`}
        </span>
      </div>
      <div className="diff-note">
        草稿 · 基于 v{baseSeqNum}，已追加 {Math.max(0, rounds - 1)} 次修改，应用后才生成 v{baseSeqNum + 1}
      </div>
      {note ? <div className="diff-note">{note}</div> : null}
      <div className="diff-body">
        {shown.map((hunk, index) => (
          <div className="diff-hunk" key={`${hunk.oldStart}-${index}`}>
            <div className="diff-hunk-head">
              @@ -{hunk.oldStart} +{hunk.newStart} @@
            </div>
            {hunk.lines.map((line, lineIndex) => (
              <div
                className={`diff-line ${line.type === "+" ? "add" : line.type === "-" ? "del" : ""}`}
                key={`${index}-${lineIndex}`}
              >
                <span className="diff-sign">{line.type === "+" ? "+" : line.type === "-" ? "-" : " "}</span>
                <span className="diff-text">{line.text || " "}</span>
              </div>
            ))}
          </div>
        ))}
        {hunks.length > shown.length ? (
          <div className="diff-more">还有 {hunks.length - shown.length} 处改动没有展开</div>
        ) : null}
      </div>
      <div className="plan-actions">
        <button className="solid-btn" onClick={onApply} disabled={disabled} type="button">
          应用修改，生成新版本（+{added} / -{removed}）
        </button>
        <button className="ghost-btn" onClick={onDiscard} disabled={disabled} type="button">
          放弃这次修改
        </button>
      </div>
    </div>
  );
}

const TrashIcon = () => (
  <svg viewBox="0 0 24 24" width="13" height="13" fill="none" stroke="currentColor" strokeWidth="1.8" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">
    <path d="M4 7h16M9 7V5h6v2M6 7l1 13h10l1-13M10 11v6M14 11v6" />
  </svg>
);

const RestoreIcon = () => (
  <svg viewBox="0 0 24 24" width="13" height="13" fill="none" stroke="currentColor" strokeWidth="1.8" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">
    <path d="M4 9a8 8 0 1 1-1 5" /><path d="M4 4v5h5" />
  </svg>
);

const PurgeIcon = () => (
  <svg viewBox="0 0 24 24" width="13" height="13" fill="none" stroke="currentColor" strokeWidth="1.8" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">
    <path d="M5 7h14M10 7V5h4v2M7 7l1 12h8l1-12" /><path d="M10 11l4 4M14 11l-4 4" />
  </svg>
);

export default function AtomsPage() {  const [projects, setProjects] = useState<Project[]>([]);
  const [workspace, setWorkspace] = useState<Workspace | null>(null);
  const [activeProjectId, setActiveProjectId] = useState("");
  const [selectedVersionId, setSelectedVersionId] = useState("");
  const [tab, setTab] = useState<"preview" | "code">("preview");
  const [requirement, setRequirement] = useState("");
  // 本地乐观消息：发送瞬间先追加用户气泡，服务端 loadWorkspace 带回同一条消息后按内容去重合并。
  const [optimisticMessages, setOptimisticMessages] = useState<Message[]>([]);
  const [phase, setPhase] = useState<Phase>("idle");
  const [plan, setPlan] = useState<Plan | null>(null);
  const [planDraft, setPlanDraft] = useState<Plan | null>(null);
  const [runId, setRunId] = useState("");
  const [steps, setSteps] = useState<Step[]>([]);
  const [error, setError] = useState("");
  const [livePreview, setLivePreview] = useState("");
  const [fullscreen, setFullscreen] = useState(false);
  const [publishUrl, setPublishUrl] = useState("");
  const [toast, setToast] = useState("");
  const [diff, setDiff] = useState<DiffHunk[] | null>(null);
  const [patchMode, setPatchMode] = useState("");
  const [patchNote, setPatchNote] = useState("");
  const [applyRunId, setApplyRunId] = useState("");
  const [draftRounds, setDraftRounds] = useState(1);
  const [intentInfo, setIntentInfo] = useState<IntentInfo | null>(null);
  const [guide, setGuide] = useState<{ hint: string; examples: string[] } | null>(null);
  const [toolInfo, setToolInfo] = useState<ToolInfo | null>(null);
  // 生成期进度：已用时（秒，秒级跳动）、已生成代码行数；timerRef 是计时 interval，
  // lastEventAtRef 记录本会话最后一次收到 SSE 事件的时刻，用于 90s 无事件慢提示。
  const [elapsedSec, setElapsedSec] = useState(0);
  const [linesReceived, setLinesReceived] = useState(0);
  const timerRef = useRef<number | null>(null);
  const lastEventAtRef = useRef<number | null>(null);
  const iframeRef = useRef<HTMLIFrameElement | null>(null);
  const composerRef = useRef<HTMLTextAreaElement | null>(null);
  const conversationRef = useRef<HTMLDivElement | null>(null);
  // 记录本会话首次观测到 generating/applying 的时刻；pending 接口未回时间戳，用它做 5 分钟中断判定。
  const runningSinceRef = useRef<number | null>(null);
  const lastRequirementRef = useRef<string>("");
  // 放弃按钮防连点：重复挂载 / 双击 / 竞态回调都不允许发第二次 discard 请求。
  const discardingRef = useRef(false);

  const busy = phase === "planning" || phase === "generating" || phase === "applying";

  // 新消息、状态变化、引导卡出现时，把对话区滚到最新，但只滚这个容器本身。
  useEffect(() => {
    const element = conversationRef.current;
    if (!element) return;
    element.scrollTop = element.scrollHeight;
  }, [workspace?.messages?.length, optimisticMessages.length, phase, guide, diff]);

  const showToast = useCallback((message: string) => {
    setToast(message);
    window.setTimeout(() => setToast(""), 2600);
  }, []);

  // 追加一条本地乐观用户消息；id 用本地前缀，避免和服务端消息冲突。
  // projectId 绑定当前项目：切项目时不会再串到别的会话里。
  const addOptimisticMessage = useCallback((text: string, projectID = "") => {
    const id = `local-${Date.now().toString(36)}-${Math.random().toString(36).slice(2, 8)}`;
    setOptimisticMessages((previous) => [
      ...previous,
      {
        id,
        projectId: projectID,
        role: "user",
        type: "text",
        payload: { text },
        createdAt: new Date().toISOString(),
      },
    ]);
  }, []);

  const stopTimer = useCallback(() => {
    if (timerRef.current != null) {
      window.clearInterval(timerRef.current);
      timerRef.current = null;
    }
  }, []);

  // 从 since（时间戳）起算已用时，每秒跳动一次；刷新后由 pending 的 steps[0].at / run.updated_at 兜底续算。
  const startTimer = useCallback(
    (since: number) => {
      stopTimer();
      const base = Number.isFinite(since) ? since : Date.now();
      const tick = () => setElapsedSec(Math.max(0, Math.floor((Date.now() - base) / 1000)));
      tick();
      timerRef.current = window.setInterval(tick, 1000);
    },
    [stopTimer],
  );

  // 组件卸载时停掉计时 interval，避免泄漏；切项目/进入 done 由 resetRunState 停表。
  useEffect(() => stopTimer, [stopTimer]);

  // 清空所有跟单次 run 绑定的临时态：切项目/无 pending 残留时调用，避免上一个会话的
  // 意图卡、步骤流、方案卡、diff 卡、错误气泡串到新会话里。
  const resetRunState = useCallback(() => {
    setPlan(null);
    setPlanDraft(null);
    setRunId("");
    setSteps([]);
    setError("");
    setDiff(null);
    setPatchMode("");
    setPatchNote("");
    setApplyRunId("");
    setDraftRounds(1);
    setIntentInfo(null);
    setGuide(null);
    setToolInfo(null);
    stopTimer();
    setElapsedSec(0);
    setLinesReceived(0);
    lastEventAtRef.current = null;
    runningSinceRef.current = null;
  }, [stopTimer]);

  const loadWorkspace = useCallback(async (id: string, keepSelected = false) => {
    const result = await api<{ ok: boolean; workspace: Workspace }>(`/api/projects/${id}`);
    const next = {
      ...result.workspace,
      project: { ...result.workspace.project, versionCount: result.workspace.versions.length },
    };
    setWorkspace(next);
    setActiveProjectId(next.project.id);
    // 新建项目时乐观消息还没有归属，落到刚创建的项目上，避免它漂浮在其它会话里。
    setOptimisticMessages((previous) =>
      previous.map((m) => (m.projectId ? m : { ...m, projectId: next.project.id })),
    );
    setPreviewLive("");
    setProjects((previous) => {
      if (previous.some((item) => item.id === next.project.id)) {
        return previous.map((item) => (item.id === next.project.id ? next.project : item));
      }
      return [next.project, ...previous];
    });
    setSelectedVersionId((previous) => {
      if (keepSelected && next.versions.some((version) => version.id === previous)) return previous;
      return next.project.currentVersionId || next.versions[0]?.id || "";
    });
    try {
      const pending = await api<{ ok: boolean; run: any }>(`/api/projects/${id}/pending`);
      const run = pending.run;
      const restoreSteps = (entries: PendingStep[] | undefined, terminal: boolean) => {
        if (!Array.isArray(entries) || entries.length === 0) {
          setSteps([]);
          return;
        }
        setSteps(
          entries.map((entry, index) => ({
            label: entry.label || STAGE_LABEL[entry.stage || ""] || "处理中",
            stage: entry.stage,
            done:
              typeof entry.done === "boolean"
                ? entry.done
                : terminal || index < entries.length - 1,
            lines: linesOf(entry) || undefined,
          })),
        );
      };
      const restoreIntent = (intent: any) => {
        // 读不出任何可展示字段时整块不渲染。
        if (!intent || !(intent.kind || intent.label || intent.skillName || intent.reason)) {
          setIntentInfo(null);
          return;
        }
        setIntentInfo({ ...intent });
      };
      if (!run || run.status === "done" || run.status === "discarded") {
        resetRunState();
        setPhase("idle");
        return;
      }
      switch (run.status) {
        case "awaiting_apply":
          // 补丁待确认：恢复 diff 卡片 + 应用/放弃按钮，同时还原历史意图与步骤流。
          setDiff(Array.isArray(run.hunks) ? run.hunks : []);
          setPatchMode(run.mode || "");
          setPatchNote(run.note || "");
          setDraftRounds(typeof run.rounds === "number" && run.rounds > 0 ? run.rounds : 1);
          setRunId(run.runId);
          setApplyRunId(run.runId);
          if (run.previewHtml) setLivePreview(run.previewHtml);
          setPlan(null);
          restoreIntent(run.intent);
          restoreSteps(run.steps, true);
          // 把原修改要求记回：放弃后可以直接重发 / 重试，不用重新描述；输入框为空时填进去。
          if (run.requirement) {
            lastRequirementRef.current = run.requirement;
            setRequirement((previous) => previous.trim() || run.requirement);
          }
          setError("");
          stopTimer();
          setElapsedSec(0);
          lastEventAtRef.current = null;
          setPhase("review");
          break;
        case "awaiting_confirm":
          // 方案待确认：恢复方案卡片 + 继续按钮，同时还原历史意图与步骤流。
          if (run.plan) setPlan(run.plan);
          setRunId(run.runId);
          setDiff(null);
          setDraftRounds(1);
          restoreIntent(run.intent);
          restoreSteps(run.steps, true);
          if (run.requirement) {
            lastRequirementRef.current = run.requirement;
            setRequirement((previous) => previous.trim() || run.requirement);
          }
          setError("");
          stopTimer();
          setElapsedSec(0);
          lastEventAtRef.current = null;
          setPhase("confirm");
          break;
        case "error":
        case "failed":
          // 失败/中断：错误气泡 + 重试入口；步骤/意图按 pending 原样还原，读不出就留空。
          // resetRunState 会清掉 runId/plan，重试就没了抓手，所以清完要按 run 写回去。
          resetRunState();
          if (run.runId) setRunId(run.runId);
          if (run.plan) setPlan(run.plan);
          restoreIntent(run.intent);
          restoreSteps(run.steps, true);
          setPhase("error");
          setError(run.error || "上一次生成失败或中断了，可以重试。");
          break;
        case "patching":
        case "generating":
        case "applying": {
          // 计时起点优先用历史步骤第一条的 at，其次 run.updated_at，最后兜底当前时刻；
          // 刷新/切项目回来都能接着算已用时，不会变成空白或永久「待生成」。
          const entries = Array.isArray(run.steps) ? run.steps : [];
          const firstAt = entries[0]?.at ? Date.parse(entries[0].at) : NaN;
          const updatedAt = run.updated_at ? Date.parse(run.updated_at) : NaN;
          const base = Number.isNaN(firstAt) ? (Number.isNaN(updatedAt) ? Date.now() : updatedAt) : firstAt;
          const elapsed = Date.now() - base;
          if (runningSinceRef.current == null) runningSinceRef.current = base;
          // 后端 15 分钟才判中断；前端提前喊超时会让用户以为任务死了，状态栏也一起消失。
          if (elapsed > 15 * 60 * 1000) {
            resetRunState();
            setPhase("error");
            setError("上一次生成超时中断了，可以重试。");
          } else {
            if (run.plan) setPlan(run.plan);
            setRunId(run.runId);
            restoreIntent(run.intent);
            restoreSteps(entries, false);
            const lastStep = entries[entries.length - 1];
            setLinesReceived(linesOf(lastStep));
            lastEventAtRef.current = base;
            startTimer(base);
            // patching 是「改代码」，不是「落版本」；只有 applying 才显示落版本文案。
            setPhase(run.status === "applying" ? "applying" : "generating");
            setError("");
          }
          break;
        }
        default:
          resetRunState();
          setPhase("idle");
          break;
      }
    } catch {
      // 恢复待确认状态失败不影响正常浏览
    }
  }, [resetRunState, startTimer, stopTimer]);

  const setPreviewLive = useCallback((value: string) => {
    setLivePreview(value);
  }, []);

  const [trashOpen, setTrashOpen] = useState(false);
  const [trashProjects, setTrashProjects] = useState<Project[]>([]);

  const refreshProjects = useCallback(async (trash = false) => {
    const query = trash ? "?trash=1" : "";
    const result = await api<{ ok: boolean; projects: Project[] }>(`/api/projects${query}`);
    if (trash) setTrashProjects(result.projects || []);
    else setProjects(result.projects || []);
  }, []);

  useEffect(() => {
    getSessionId();
    let alive = true;
    Promise.all([
      api<{ ok: boolean; projects: Project[] }>("/api/projects"),
      api<{ ok: boolean; projects: Project[] }>("/api/projects?trash=1").catch(() => ({ ok: false, projects: [] })),
    ])
      .then(([result, trash]) => {
        if (!alive) return;
        setProjects(result.projects || []);
        // 回收站计数要在首屏就有值，否则刷新后恒为 0。
        setTrashProjects(trash.projects || []);
        if (result.projects?.[0]) {
          loadWorkspace(result.projects[0].id).catch((reason: Error) => setError(reason.message));
        }
      })
      .catch((reason: Error) => setError(reason.message));
    return () => {
      alive = false;
    };
  }, [loadWorkspace]);

  useEffect(() => {
    if (plan) setPlanDraft(clonePlan(plan));
    else setPlanDraft(null);
  }, [plan]);

  useEffect(() => {
    const handler = async (event: MessageEvent) => {
      const frame = iframeRef.current;
      if (!frame || event.source !== frame.contentWindow) return;
      const message = event.data;
      if (!message || message.source !== "atom-app" || !workspace?.project.id) return;
      const target = frame.contentWindow;
      try {
        if (message.op === "tools") {
          const list = await api<{ ok: boolean; tools: any[] }>("/api/tools");
          target?.postMessage(
            { source: "atoms-host", id: message.id, ok: true, data: list.tools || [] },
            "*",
          );
          return;
        }
        if (message.op === "tool") {
          const toolPayload = message.payload || {};
          if (!toolPayload.name) throw new Error("缺少工具名");
          const result = await api<{ ok: boolean; data: any }>(
            `/api/projects/${workspace.project.id}/tools`,
            { method: "POST", body: JSON.stringify({ name: toolPayload.name, args: toolPayload.args || {} }) },
          );
          target?.postMessage(
            { source: "atoms-host", id: message.id, ok: true, data: result.data },
            "*",
          );
          return;
        }
        const payload = { ...(message.payload || {}), op: message.op };
        const result = await api<{ ok: boolean; data: any }>(
          `/api/projects/${workspace.project.id}/records`,
          { method: "POST", body: JSON.stringify(payload) },
        );
        target?.postMessage(
          { source: "atoms-host", id: message.id, ok: true, data: result.data },
          "*",
        );
      } catch (reason: any) {
        target?.postMessage(
          { source: "atoms-host", id: message.id, ok: false, error: reason?.message || "数据操作失败" },
          "*",
        );
      }
    };
    window.addEventListener("message", handler);
    return () => window.removeEventListener("message", handler);
  }, [workspace?.project.id]);

  const selectedVersion = useMemo(() => {
    if (!workspace) return null;
    return (
      workspace.versions.find((version) => version.id === selectedVersionId) ||
      workspace.versions[0] ||
      null
    );
  }, [workspace, selectedVersionId]);

  const currentVersion = useMemo(() => {
    if (!workspace) return null;
    return workspace.versions.find((version) => version.id === workspace.project.currentVersionId) || null;
  }, [workspace]);

  const displayHtml = useMemo(() => {
    if (!selectedVersion || !workspace) return "";
    if (livePreview) return livePreview;
    return injectPreview(selectedVersion.html, workspace.project.id);
  }, [livePreview, selectedVersion, workspace]);

  const publishedUrl = useMemo(() => {
    if (publishUrl) return publishUrl;
    if (!workspace?.project.publishedSlug || typeof window === "undefined") return "";
    return `${window.location.origin}/p/${workspace.project.publishedSlug}`;
  }, [publishUrl, workspace?.project.publishedSlug]);

  const title =
    workspace?.project.title ||
    (plan?.title ?? "") ||
    (phase === "planning" ? "正在拆解需求…" : "新应用");

  const handleStreamEvent = useCallback((event: string, data: any, projectId: string) => {
    lastEventAtRef.current = Date.now();
    if (event === "intent") {
      const info = data as IntentInfo;
      setIntentInfo(info);
      const label = INTENT_LABEL[info.kind] || info.label || "意图";
      setSteps((previous) => [
        ...previous.map((step) => ({ ...step, done: true })),
        { label: `识别意图：${label}${info.skillName ? ` · 技能 ${info.skillName}` : ""}`, done: false },
      ]);
      return;
    }
    if (event === "tool") {
      setToolInfo({ name: data.name, ok: data.ok, ms: data.ms, data: data.data });
      setSteps((previous) => [
        ...previous.map((step) => ({ ...step, done: true })),
        { label: `调用工具 ${data.name}${data.ok === false ? "（失败）" : ""}`, done: data.ok !== false },
      ]);
      return;
    }
    if (event === "answer") {
      setToolInfo((previous) =>
        previous ? { ...previous, text: data.text } : { name: "", ok: true, text: data.text },
      );
      return;
    }
    if (event === "step") {
      // 「正在写代码」和它的行数进度属于同一条步骤：第一次出现就占一行显示 0 行，
      // 后续所有进度都在这行原地改数字，绝不追加新行。
      const progressStage = data.stage === "writing" || data.stage === "generate";
      const hasProgress = typeof data.lines === "number" || typeof data.chars === "number";
      if (progressStage || hasProgress) {
        const lines = linesOf(data);
        setLinesReceived(lines);
        setSteps((previous) => {
          const label = data.label || STAGE_LABEL[data.stage] || "处理中";
          const next = [...previous];
          let index = -1;
          for (let i = next.length - 1; i >= 0; i -= 1) {
            if (next[i].stage === "writing" || next[i].stage === "generate") {
              index = i;
              break;
            }
          }
          if (index >= 0) {
            next[index] = { ...next[index], label, stage: "writing", lines };
            return next;
          }
          return [...next.map((step) => ({ ...step, done: true })), { label, stage: "writing", lines }];
        });
      } else {
        setLinesReceived(0);
        setSteps((previous) => [
          ...previous.map((step) => ({ ...step, done: true })),
          { label: data.label || STAGE_LABEL[data.stage] || "处理中", stage: data.stage },
        ]);
      }
      return;
    }
    if (event === "plan") {
      if (data.plan) setPlan(data.plan);
      if (data.runId) setRunId(data.runId);
      return;
    }
    if (event === "awaiting_confirm") {
      if (data.plan) setPlan(data.plan);
      if (data.runId) setRunId(data.runId);
      setPhase("confirm");
      return;
    }
    if (event === "diff" || event === "awaiting_apply") {
      if (data.runId) {
        setRunId(data.runId);
        setApplyRunId(data.runId);
      }
      setPatchMode(data.mode || "patch");
      setPatchNote(data.note || "");
      setDiff(Array.isArray(data.hunks) ? data.hunks : []);
      setDraftRounds(typeof data.rounds === "number" && data.rounds > 0 ? data.rounds : 1);
      if (data.previewHtml) setPreviewLive(data.previewHtml);
      setSteps((previous) => previous.map((step) => ({ ...step, done: true })));
      setPhase("review");
      return;
    }
    if (event === "artifact") {
      setPhase("done");
      setPlan(null);
      setDiff(null);
      setPatchMode("");
      setPatchNote("");
      setApplyRunId("");
      setDraftRounds(1);
      stopTimer();
      setElapsedSec(0);
      const preview = data.previewHtml || (data.html ? injectPreview(data.html, projectId) : "");
      if (preview) setPreviewLive(preview);
      setSteps((previous) => previous.map((step) => ({ ...step, done: true })));
      // 新版本落库后立刻刷新侧栏顺序：该项目跳到第一条；只刷列表，不动消息 / phase / pending 恢复态。
      refreshProjects(false);
      return;
    }
    if (event === "error") {
      stopTimer();
      setError(data.message || "生成失败");
      setPhase("error");
      return;
    }
    if (event === "done" && data.intent === "tool_call") {
      setSteps((previous) => previous.map((step) => ({ ...step, done: true })));
      setPhase("done");
      return;
    }
    if (event === "done" && data.awaiting) {
      setPhase(data.stage === "diff" ? "review" : "confirm");
      return;
    }
    if (event === "done" && data.ok && data.intent !== "tool_call") {
      // 成功收尾（artifact 之外的兜底路径）：同样刷新侧栏顺序，不打断会话状态。
      refreshProjects(false);
    }
  }, [setPreviewLive, stopTimer, refreshProjects]);

  const startGeneration = useCallback(
    async (override?: string) => {
      const text = (override ?? requirement).trim();
      if (!text || busy) return;
      lastRequirementRef.current = text;
      // 发送瞬间：清空输入框，同时把用户消息作为乐观项立刻渲染到会话区；
      // 原文保留在 text 里继续用于后续请求，不会丢。
      setRequirement("");
      addOptimisticMessage(text);
      setError("");
      setPlan(null);
      setPlanDraft(null);
      setRunId("");
      setSteps([]);
      setPreviewLive("");
      setPublishUrl("");
      setDiff(null);
      setPatchMode("");
      setPatchNote("");
      setApplyRunId("");
      setGuide(null);
      runningSinceRef.current = null;
      stopTimer();
      setElapsedSec(0);
      setLinesReceived(0);
      lastEventAtRef.current = null;
      startTimer(Date.now());
      setPhase("planning");
      let projectId = activeProjectId || workspace?.project.id || "";
      const isRevise = Boolean(projectId && workspace?.project.currentVersionId);
      // 草稿续改：review 态已有待应用补丁，这条消息继续改同一条草稿，带上 runId 复用。
      const continueDraft = phase === "review" && Boolean(applyRunId);
      const draftRunId = applyRunId;
      try {
        const preview = await api<{ ok: boolean; intent: IntentInfo }>("/api/intent", {
          method: "POST",
          body: JSON.stringify({ text, projectId }),
        });
        const guess = preview.intent;
        setIntentInfo(guess || null);
        // 没识别到新建/修改：不生成、不建项目，只引导用户把需求再说一遍。
        if (guess?.action === "clarify") {
          setGuide({
            hint: guess.hint || "我没看出你是想新建一个应用，还是改现在的应用。说说具体要做什么就行。",
            examples: guess.examples || [],
          });
          setSteps([]);
          stopTimer();
          setElapsedSec(0);
          setPhase("idle");
          window.setTimeout(() => composerRef.current?.focus(), 0);
          return;
        }
        if (guess?.action === "tool") {
          const toolName = guess.tools?.[0];
          if (toolName) {
            const result = await api<{ ok: boolean; data: any; tool: string; ms: number }>(
              projectId ? `/api/projects/${projectId}/tools` : "/api/tools/run",
              {
                method: "POST",
                body: JSON.stringify({ name: toolName, args: guess.slots || {} }),
              },
            );
            const name = result.tool || toolName;
            setToolInfo({ name, ok: true, data: result.data, ms: result.ms, text: describeTool(name, result.data) });
            setSteps([{ label: `识别意图：直接调工具 · ${name}`, done: true }]);
            stopTimer();
            setElapsedSec(0);
            setPhase("done");
            return;
          }
        }
        if (!projectId) {
          const created = await api<{ ok: boolean; project: Project }>("/api/projects", {
            method: "POST",
            body: JSON.stringify({ title: text.slice(0, 28) }),
          });
          projectId = created.project.id;
          await loadWorkspace(projectId);
          await refreshProjects();
        }
        const endpoint = isRevise ? "revise" : "generate";
        const requestBody: Record<string, string> = { requirement: text };
        if (continueDraft) requestBody.runId = draftRunId;
        const response = await fetch(`/api/projects/${projectId}/${endpoint}`, {
          method: "POST",
          headers: { "Content-Type": "application/json", "X-Atoms-Session": getSessionId() },
          body: JSON.stringify(requestBody),
        });
        await streamSSE(response, (event, data) => handleStreamEvent(event, data, projectId));
        await loadWorkspace(projectId, true);
      } catch (reason: any) {
        setError(reason?.message || "生成失败");
        setPhase("error");
        if (projectId) loadWorkspace(projectId, true).catch(() => undefined);
      }
    },
    [activeProjectId, workspace?.project.id, workspace?.project.currentVersionId, requirement, busy, phase, applyRunId, loadWorkspace, refreshProjects, handleStreamEvent, setPreviewLive, addOptimisticMessage, stopTimer, startTimer],
  );

  const confirmPlan = useCallback(async () => {
    if (!workspace || !plan || !runId || busy) return;
    setError("");
    stopTimer();
    setElapsedSec(0);
    setLinesReceived(0);
    lastEventAtRef.current = Date.now();
    startTimer(Date.now());
    setPhase("generating");
    setSteps((previous) => [
      ...previous.map((step) => ({ ...step, done: true })),
      { label: "正在写代码", stage: "generate" },
    ]);
    try {
      await postSSE(
        `/api/projects/${workspace.project.id}/resume`,
        { runId, plan },
        (event, data) => handleStreamEvent(event, data, workspace.project.id),
      );
      await loadWorkspace(workspace.project.id, true);
    } catch (reason: any) {
      setError(reason?.message || "生成失败");
      setPhase("error");
    }
  }, [workspace, plan, runId, busy, loadWorkspace, handleStreamEvent, stopTimer, startTimer]);

  const applyPatch = useCallback(async () => {
    if (!workspace || !applyRunId || busy) return;
    setError("");
    stopTimer();
    setElapsedSec(0);
    setLinesReceived(0);
    lastEventAtRef.current = Date.now();
    startTimer(Date.now());
    setPhase("applying");
    setSteps([{ label: "正在把改动写进新版本", stage: "persist" }]);
    try {
      await postSSE(
        `/api/projects/${workspace.project.id}/resume`,
        { runId: applyRunId },
        (event, data) => handleStreamEvent(event, data, workspace.project.id),
      );
      await loadWorkspace(workspace.project.id);
      showToast("已应用修改，生成新版本");
    } catch (reason: any) {
      setError(reason?.message || "应用失败");
      setPhase("error");
    }
  }, [workspace, applyRunId, busy, loadWorkspace, handleStreamEvent, showToast, stopTimer, startTimer]);

  // 错误态原地重试：同一个 run 走 resume，不再逼用户重新描述需求。
  const resumeRun = useCallback(
    async (targetRunId: string) => {
      if (!workspace || busy || !targetRunId) return;
      setError("");
      stopTimer();
      setElapsedSec(0);
      setLinesReceived(0);
      lastEventAtRef.current = Date.now();
      startTimer(Date.now());
      setPhase("generating");
      try {
        await postSSE(
          `/api/projects/${workspace.project.id}/resume`,
          { runId: targetRunId },
          (event, data) => handleStreamEvent(event, data, workspace.project.id),
        );
        await loadWorkspace(workspace.project.id, true);
      } catch (reason: any) {
        const message = reason?.message || "生成失败";
        // run 里没有方案（中断在方案之前）时 resume 会 400，别让重试变成死路：
        // 直接按原需求重跑一遍。
        if (message.includes("缺少方案") || message.includes("生成任务不存在")) {
          setPhase("idle");
          await startGeneration();
          return;
        }
        setError(message);
        setPhase("error");
      }
    },
    [workspace, busy, loadWorkspace, handleStreamEvent, stopTimer, startTimer, startGeneration],
  );


  const discardPatch = useCallback(async () => {
    if (!workspace || !applyRunId || discardingRef.current) return;
    discardingRef.current = true;
    try {
      await api(`/api/projects/${workspace.project.id}/discard`, {
        method: "POST",
        body: JSON.stringify({ runId: applyRunId }),
      });
      // 保留用户已输入的修改要求：放回上次发送的原文，可以直接改完重发或重试，不把用户打回原点。
      if (lastRequirementRef.current) setRequirement(lastRequirementRef.current);
      setDiff(null);
      setPatchMode("");
      setPatchNote("");
      setApplyRunId("");
      setDraftRounds(1);
      setRunId("");
      setPreviewLive("");
      setSteps([]);
      stopTimer();
      setElapsedSec(0);
      setLinesReceived(0);
      lastEventAtRef.current = null;
      setPhase("idle");
      await loadWorkspace(workspace.project.id, true);
      showToast("已放弃修改");
    } catch (reason: any) {
      setError(reason?.message || "放弃失败");
    } finally {
      discardingRef.current = false;
    }
  }, [workspace, applyRunId, loadWorkspace, showToast, setPreviewLive, stopTimer]);

  const regenerate = useCallback(() => {
    setPlan(null);
    setPlanDraft(null);
    setRunId("");
    setError("");
    setPhase("idle");
    setSteps([]);
    stopTimer();
    setElapsedSec(0);
    setLinesReceived(0);
    lastEventAtRef.current = null;
  }, [stopTimer]);

  const restoreVersion = useCallback(
    async (versionId: string) => {
      if (!workspace) return;
      try {
        const result = await api<{ ok: boolean; version: Version }>(
          `/api/projects/${workspace.project.id}/versions/restore`,
          { method: "POST", body: JSON.stringify({ versionId }) },
        );
        await loadWorkspace(workspace.project.id);
        setPreviewLive("");
        showToast(`已恢复到 v${result.version?.seq || ""}`);
      } catch (reason: any) {
        setError(reason?.message || "恢复失败");
        setPhase("error");
      }
    },
    [workspace, loadWorkspace, showToast, setPreviewLive],
  );

  const publishVersion = useCallback(async () => {
    if (!workspace || !selectedVersion) return;
    try {
      const result = await api<{ ok: boolean; url: string; slug: string; versionId: string }>(
        `/api/projects/${workspace.project.id}/publish`,
        {
          method: "POST",
          body: JSON.stringify({ versionId: selectedVersion.id }),
        },
      );
      setPublishUrl(result.url);
      await loadWorkspace(workspace.project.id, true);
      showToast("发布成功");
    } catch (reason: any) {
      setError(reason?.message || "发布失败");
      setPhase("error");
    }
  }, [workspace, selectedVersion, loadWorkspace, showToast]);

  const newProject = useCallback(async () => {
    // 清空跟单次会话 / 单次 run 绑定的临时态；不动服务端项目本身。
    const clearTransient = () => {
      setSelectedVersionId("");
      setRequirement("");
      setOptimisticMessages([]);
      runningSinceRef.current = null;
      stopTimer();
      setElapsedSec(0);
      setLinesReceived(0);
      lastEventAtRef.current = null;
      setPhase("idle");
      setPlan(null);
      setPlanDraft(null);
      setRunId("");
      setSteps([]);
      setError("");
      setPreviewLive("");
      setPublishUrl("");
      setTab("preview");
      setDiff(null);
      setPatchMode("");
      setPatchNote("");
      setApplyRunId("");
      setDraftRounds(1);
      setIntentInfo(null);
      setGuide(null);
      setToolInfo(null);
    };

    // 空壳判定：当前项目没有版本、也没有服务端消息（本地乐观消息不算已落库内容）。
    const isEmptyShell =
      workspace != null &&
      workspace.versions.length === 0 &&
      (workspace.messages || []).length === 0;

    if (isEmptyShell) {
      // 复用这条空项目：只清视图，不新建，避免侧栏堆一堆重复空壳。
      clearTransient();
      return;
    }

    clearTransient();
    setWorkspace(null);
    setActiveProjectId("");
    try {
      const created = await api<{ ok: boolean; project: Project }>("/api/projects", {
        method: "POST",
        body: JSON.stringify({ title: "新对话" }),
      });
      await loadWorkspace(created.project.id);
      await refreshProjects(false);
    } catch (reason: any) {
      setError(reason?.message || "新建对话失败");
    }
  }, [workspace, loadWorkspace, refreshProjects, stopTimer]);

  // 删除对话：先软删除进回收站；后端在项目正在生成时会回 409 + 中文 message，这里原样弹成提示，不静默吞掉。
  const deleteProject = useCallback(
    async (project: Project) => {
      const title = project.title || "未命名应用";
      const confirmed = window.confirm(`确定删除对话「${title}」吗？删除后会先进入回收站，保留 3 天后自动清除。`);
      if (!confirmed) return;
      try {
        await api(`/api/projects/${project.id}`, { method: "DELETE" });
        showToast("已删除，可在回收站恢复");
        if (activeProjectId === project.id) newProject();
        await refreshProjects(false);
      } catch (reason: any) {
        showToast(reason?.message || "删除失败");
      }
    },
    [activeProjectId, newProject, refreshProjects, showToast],
  );

  // 回收站恢复：回到正常项目列表。
  const restoreProject = useCallback(
    async (project: Project) => {
      try {
        await api(`/api/projects/${project.id}/restore`, { method: "POST" });
        showToast("已恢复到项目列表");
        await refreshProjects(false);
        await refreshProjects(true);
      } catch (reason: any) {
        showToast(reason?.message || "恢复失败");
      }
    },
    [refreshProjects, showToast],
  );

  // 回收站彻底删除：二次确认，文案明确不可恢复。
  const purgeProject = useCallback(
    async (project: Project) => {
      const title = project.title || "未命名应用";
      const confirmed = window.confirm(`彻底删除「${title}」？删除后不可恢复，版本与记录都会一并清除。`);
      if (!confirmed) return;
      try {
        await api(`/api/projects/${project.id}/purge`, { method: "POST" });
        showToast("已彻底删除");
        await refreshProjects(true);
      } catch (reason: any) {
        showToast(reason?.message || "彻底删除失败");
      }
    },
    [refreshProjects, showToast],
  );

  const copyUrl = useCallback(async (url: string) => {
    try {
      if (navigator.clipboard && window.isSecureContext) {
        await navigator.clipboard.writeText(url);
      } else {
        const area = document.createElement("textarea");
        area.value = url;
        area.style.position = "fixed";
        area.style.opacity = "0";
        document.body.appendChild(area);
        area.select();
        document.execCommand("copy");
        document.body.removeChild(area);
      }
      showToast("链接已复制");
    } catch {
      showToast("复制失败，请手动复制");
    }
  }, [showToast]);

  const handleComposerKeyDown = (event: ReactKeyboardEvent<HTMLTextAreaElement>) => {
    if ((event.metaKey || event.ctrlKey) && event.key === "Enter") {
      event.preventDefault();
      startGeneration();
    }
  };

  const previewFrame = (
    <div className="preview-frame">
      {selectedVersion ? (
        <iframe
          key={`${selectedVersion.id}-${livePreview ? "live" : "stored"}`}
          ref={iframeRef}
          title="应用预览"
          sandbox="allow-scripts allow-forms allow-modals"
          srcDoc={displayHtml}
        />
      ) : (
        <div className="preview-placeholder">
          <div>
            <div className="placeholder-mark">A</div>
            <div className="placeholder-title">应用会在这里运行</div>
            <div className="placeholder-copy">
              先描述你的想法。确认方案后，Atoms 会生成一个可交互的页面，并在这里直接预览。
            </div>
          </div>
        </div>
      )}
    </div>
  );

  // 合并服务端消息与本地乐观项：服务端已带回同一条用户消息时，按内容去掉乐观项，避免重复气泡。
  // 关键：乐观项只在它所属的项目里显示，否则一个会话里打的字会「串」到其它会话。
  const messages = useMemo(() => {
    const server = workspace?.messages || [];
    const serverUserTexts = new Set(
      server.filter((m) => m.role === "user").map((m) => messageText(m).trim()),
    );
    const pending = optimisticMessages.filter(
      (m) =>
        (!m.projectId || m.projectId === activeProjectId) &&
        !serverUserTexts.has(messageText(m).trim()),
    );
    return [...server, ...pending];
  }, [workspace?.messages, optimisticMessages, activeProjectId]);
  const showIntro = !workspace || (workspace.versions.length === 0 && messages.length === 0 && phase === "idle");
  const pendingPlan = phase === "confirm" && planDraft ? planDraft : null;
  // 生成期进度：当前阶段取最后一条未完成步骤；90s 没收到新事件提示响应较慢（只提示，不中断请求）。
  const activeStep = steps.some((step) => !step.done)
    ? [...steps].reverse().find((step) => !step.done) || steps[steps.length - 1]
    : steps[steps.length - 1];
  const slowHint =
    lastEventAtRef.current != null && Date.now() - lastEventAtRef.current > 90 * 1000;
  const showRunProgress = phase === "planning" || phase === "generating" || phase === "applying";

  return (
    <div className="shell">
      <aside className="sidebar">
        <div className="brand">
          <div className="brand-mark">A</div>
          <div>
            <div className="brand-name">Atoms</div>
            <div className="brand-sub">Idea → App</div>
          </div>
        </div>
        <button className="sidebar-action" onClick={newProject} type="button">
          <span>+</span> 新对话
        </button>
        <div className="sidebar-tabs">
          <button
            className={`sidebar-tab ${!trashOpen ? "active" : ""}`}
            type="button"
            onClick={() => setTrashOpen(false)}
          >
            项目 <span className="sidebar-tab-count">{projects.length}</span>
          </button>
          <button
            className={`sidebar-tab ${trashOpen ? "active" : ""}`}
            type="button"
            onClick={() => {
              setTrashOpen(true);
              // 切到回收站必须重新拉一次，否则只在恢复/彻底删除后才更新，进去永远显示为空。
              refreshProjects(true).catch((reason: Error) => setError(reason.message));
            }}
          >
            回收站 <span className="sidebar-tab-count">{trashProjects.length}</span>
          </button>
        </div>
        <div className="project-list">
          {trashOpen ? (
            trashProjects.length === 0 ? (
              <div className="project-empty">回收站为空，已删除的对话会在这里保留 3 天后自动清除。</div>
            ) : (
              trashProjects.map((project) => (
                <div className="project-item trash-item" key={project.id}>
                  <div className="project-title">{project.title || "未命名应用"}</div>
                  <div className="project-meta">
                    <span>删除于 {formatDate(project.deletedAt || project.updatedAt)}</span>
                    <span>
                      {project.daysLeft != null ? `还剩 ${project.daysLeft} 天自动清除` : "即将自动清除"}
                    </span>
                  </div>
                  <div className="trash-actions">
                    <button
                      className="icon-btn"
                      type="button"
                      title="恢复"
                      aria-label="恢复"
                      onClick={() => restoreProject(project)}
                    >
                      <RestoreIcon />
                      <span className="icon-tip">恢复</span>
                    </button>
                    <button
                      className="icon-btn danger"
                      type="button"
                      title="彻底删除"
                      aria-label="彻底删除"
                      onClick={() => purgeProject(project)}
                    >
                      <PurgeIcon />
                      <span className="icon-tip">彻底删除</span>
                    </button>
                  </div>
                </div>
              ))
            )
          ) : projects.length === 0 ? (
            <div className="project-empty">还没有项目。描述一个想法，Atoms 会把它变成应用。</div>
          ) : (
            projects.map((project) => (
              <div
                key={project.id}
                className={`project-item ${activeProjectId === project.id ? "active" : ""}`}
                role="button"
                tabIndex={0}
                onClick={() => {
                  // 切项目先清掉上一个会话的临时态，否则气泡/方案卡会串到新会话。
                  setOptimisticMessages([]);
                  resetRunState();
                  setPreviewLive("");
                  loadWorkspace(project.id).catch((reason: Error) => setError(reason.message));
                }}
                onKeyDown={(event: ReactKeyboardEvent<HTMLDivElement>) => {
                  if (event.key === "Enter") {
                    setOptimisticMessages([]);
                    resetRunState();
                    setPreviewLive("");
                    loadWorkspace(project.id).catch((reason: Error) => setError(reason.message));
                  }
                }}
              >
                <div className="project-main">
                  <div className="project-title">{project.title || "未命名应用"}</div>
                  <div className="project-meta">
                    <span>{project.versionCount} 个版本</span>
                    <span>{formatDate(project.updatedAt)}</span>
                  </div>
                </div>
                <button
                  className="icon-btn trash-btn"
                  type="button"
                  title="删除"
                  aria-label="删除对话"
                  onClick={(event) => {
                    event.stopPropagation();
                    deleteProject(project);
                  }}
                >
                  <TrashIcon />
                  <span className="icon-tip">删除</span>
                </button>
              </div>
            ))
          )}
        </div>
        <div className="sidebar-footer">
          <div>
            <span className="footer-dot" />
            Eino · Postgres · 匿名会话
          </div>
          <div>方案先行，确认后写代码</div>
        </div>
      </aside>

      <main className="main">
        <header className="topbar">
          <div className="topbar-title">
            <h1>{title}</h1>
            {workspace ? <span className="badge">v{workspace.versions.length}</span> : <span className="badge">新应用</span>}
            {phase === "confirm" ? <span className="badge live">等待确认</span> : null}
            {phase === "review" ? <span className="badge live">待应用改动</span> : null}
            {phase === "generating" || phase === "applying" ? <span className="badge live">处理中</span> : null}
          </div>
          <div className="topbar-actions">
            {workspace?.versions.length ? (
              <select
                aria-label="选择版本"
                className="soft-btn"
                value={selectedVersionId}
                onChange={(event) => {
                  setSelectedVersionId(event.target.value);
                  setTab("preview");
                  setPreviewLive("");
                }}
              >
                {workspace.versions.map((version) => (
                  <option key={version.id} value={version.id}>
                    {versionLabel(version)}
                  </option>
                ))}
              </select>
            ) : null}
            {selectedVersion && currentVersion && selectedVersion.id !== currentVersion.id ? (
              <button className="ghost-btn" type="button" onClick={() => restoreVersion(selectedVersion.id)}>
                恢复此版本
              </button>
            ) : null}
            {selectedVersion ? (
              <button className="solid-btn" type="button" onClick={publishVersion} disabled={busy}>
                发布
              </button>
            ) : null}
          </div>
        </header>

        <div className="stage">
          <section className="conversation">
            <div className="conversation-scroll" ref={conversationRef}>
              {showIntro ? (
                <div className="workspace-intro">
                  <div className="eyebrow">Describe it. Confirm it. Ship it.</div>
                  <h2 className="intro-title">把一句话，变成一个真正能用的应用。</h2>
                  <p className="intro-copy">
                    Atoms 会先把需求拆成方案，和你会对一遍数据表、页面和交互，再调用模型写代码。
                    生成物会经过校验，最后发布成一个可以直接打开的链接。
                  </p>
                  <div className="template-grid">
                    {TEMPLATES.map((template) => (
                      <button
                        key={template.title}
                        className="template-card"
                        type="button"
                        onClick={() => {
                          setRequirement(template.requirement);
                          startGeneration(template.requirement);
                        }}
                      >
                        <div className="template-title">
                          <span style={{ color: "var(--accent)" }}>◇</span>
                          {template.title}
                        </div>
                        <div className="template-desc">{template.desc}</div>
                      </button>
                    ))}
                  </div>
                </div>
              ) : null}

              {messages.map((message) => {
                if (message.role === "user") {
                  return (
                    <div className="message user" key={message.id}>
                      <div className="message-bubble">{messageText(message)}</div>
                    </div>
                  );
                }
                if (message.type === "plan" && message.payload?.plan) {
                  return (
                    <div className="message assistant" key={message.id}>
                      <div className="message-avatar">A</div>
                      <PlanSummary plan={message.payload.plan} />
                    </div>
                  );
                }
                if (message.type === "artifact") {
                  return (
                    <div className="message assistant" key={message.id}>
                      <div className="message-avatar">A</div>
                      <div className="message-bubble">
                        已生成 {message.payload?.seq ? `v${message.payload.seq}` : "新版本"}，
                        {(() => {
                          // 老消息 payload 里只有 chars，用同 seq 的版本补真实行数，最后才按字符折算。
                          const seq = message.payload?.seq;
                          const matched = seq ? workspace?.versions.find((v) => v.seq === seq) : null;
                          const lines =
                            message.payload?.lines ||
                            matched?.lines ||
                            (message.payload?.chars ? Math.max(1, Math.floor(message.payload.chars / 40)) : 0);
                          return lines ? ` ${lines} 行代码，` : "";
                        })()}
                        右侧可以直接试用。
                      </div>
                    </div>
                  );
                }
                if (message.type === "error") {
                  return (
                    <div className="message assistant" key={message.id}>
                      <div className="message-avatar">!</div>
                      <div className="message-bubble message-error">{messageText(message) || "生成失败"}</div>
                    </div>
                  );
                }
                return messageText(message) ? (
                  <div className="message assistant" key={message.id}>
                    <div className="message-avatar">A</div>
                    <div className="message-bubble">{messageText(message)}</div>
                  </div>
                ) : null;
              })}

              {intentInfo ? (
                <div className="intent-chip">
                  <span className="intent-kind">{INTENT_LABEL[intentInfo.kind] || intentInfo.label || "意图"}</span>
                  {intentInfo.skillName ? <span className="chip">{intentInfo.skillName}</span> : null}
                  {intentInfo.tools && intentInfo.tools.length > 0 ? (
                    <span className="chip">工具：{intentInfo.tools.join("、")}</span>
                  ) : null}
                  <span className="intent-reason">{intentInfo.reason}</span>
                </div>
              ) : null}

              {guide ? (
                <div className="guide-card">
                  <div className="guide-title">这句话我没判断出要做什么，先没有开工</div>
                  <div className="guide-hint">{guide.hint}</div>
                  {guide.examples.length > 0 ? (
                    <div className="guide-examples">
                      {guide.examples.map((example) => (
                        <button
                          className="guide-example"
                          key={example}
                          type="button"
                          onClick={() => {
                            setRequirement(example);
                            composerRef.current?.focus();
                          }}
                        >
                          {example}
                        </button>
                      ))}
                    </div>
                  ) : null}
                  <div className="guide-foot">点一句示例会填进输入框，你可以改完再发。</div>
                </div>
              ) : null}

              {toolInfo ? (
                <div className="message assistant">
                  <div className="message-avatar">A</div>
                  <div className="tool-bubble">
                    <div className="tool-head">
                      {toolInfo.name ? `调用工具 · ${toolInfo.name}` : "工具结果"}
                      {toolInfo.ms ? ` · ${toolInfo.ms}ms` : ""}
                    </div>
                    {toolInfo.text ? <div className="tool-text">{toolInfo.text}</div> : null}
                    {toolInfo.data ? <pre className="tool-json">{JSON.stringify(toolInfo.data, null, 2)}</pre> : null}
                  </div>
                </div>
              ) : null}

              {showRunProgress ? (
                <div className="run-progress">
                  <div className="run-stage">{activeStep?.label || "正在连接模型…"}</div>
                  <div className="run-meta">
                    <span>已用时 {elapsedSec} 秒</span>
                    {linesReceived > 0 ? <span>已生成 {linesReceived} 行</span> : null}
                    {slowHint ? (
                      <span className="run-slow">模型响应较慢，已自动重试，可继续等待或稍后重试</span>
                    ) : null}
                  </div>
                </div>
              ) : null}

              {steps.length > 0 && busy ? (
                <div className="timeline">
                  {steps.map((step, index) => (
                    <div className={`timeline-item ${step.done ? "done" : ""}`} key={`${step.label}-${index}`}>
                      <span className="timeline-dot" />
                      {step.label}
                    </div>
                  ))}
                </div>
              ) : null}

              {pendingPlan ? (
                <PlanEditor
                  plan={pendingPlan}
                  onChange={(next) => {
                    setPlan(next);
                    setPlanDraft(next);
                  }}
                  onConfirm={confirmPlan}
                  onRegenerate={regenerate}
                  disabled={busy}
                />
              ) : null}

              {phase === "review" && diff ? (
                <DiffCard
                  hunks={diff}
                  mode={patchMode}
                  note={patchNote}
                  rounds={draftRounds}
                  baseSeq={currentVersion?.seq ?? 0}
                  onApply={applyPatch}
                  onDiscard={discardPatch}
                  disabled={busy}
                />
              ) : null}

              {error ? (
                <div className="error-box">
                  <div className="error-title">这一步没有完成</div>
                  <div>{error}</div>
                  <div className="error-actions">
                    <button
                      className="soft-btn"
                      type="button"
                      onClick={() => {
                        setError("");
                        // 重试必须落在一个真会发请求的分支上：以前 plan 在、runId 在但
                        // confirmPlan 的守卫不满足时会静默 return，点了像没反应。
                        if (diff && applyRunId) applyPatch();
                        else if (applyRunId || runId) resumeRun(applyRunId || runId);
                        else if (plan && runId) confirmPlan();
                        else startGeneration(lastRequirementRef.current);
                      }}
                      disabled={busy}
                    >
                      重试
                    </button>
                    <button className="ghost-btn" type="button" onClick={regenerate} disabled={busy}>
                      重新描述
                    </button>
                  </div>
                </div>
              ) : null}

              {workspace && workspace.versions.length === 0 && !busy && phase !== "confirm" && phase !== "review" ? (
                <div className="workspace-intro" style={{ marginTop: 18 }}>
                  <div className="eyebrow">Next</div>
                  <h2 className="intro-title" style={{ fontSize: 22 }}>
                    这个项目还没有版本。
                  </h2>
                  <p className="intro-copy">在下方继续描述，Atoms 会先生成方案，确认后再写代码。</p>
                </div>
              ) : null}
            </div>

            <div className="composer-wrap">
              <div className="composer">
                <textarea
                  ref={composerRef}
                  value={requirement}
                  onChange={(event) => setRequirement(event.target.value)}
                  onKeyDown={handleComposerKeyDown}
                  placeholder={
                    workspace?.project.currentVersionId
                      ? "说要改什么，Atoms 只改这几行，先给你看 diff，确认后再生成新版本…"
                      : "例如：做一个客户跟进台账，字段有客户名称、阶段、负责人、预计金额、下次跟进时间…"
                  }
                  disabled={busy}
                />
                <div className="composer-footer">
                  <span className="composer-note">
                    {busy
                      ? phase === "planning"
                        ? "正在拆解需求…"
                        : phase === "applying"
                          ? "正在落版本…"
                          : "正在改代码…"
                      : workspace?.project.currentVersionId
                        ? "只出改动片段，先看 diff 再落版本 · ⌘/Ctrl + Enter"
                        : "先出方案，确认后再写代码 · 没看明白会让你再补一句 · ⌘/Ctrl + Enter"}
                  </span>
                  <button className="send-btn" type="button" onClick={() => startGeneration()} disabled={busy || !requirement.trim()}>
                    {busy ? "处理中" : "发送"}
                  </button>
                </div>
              </div>
            </div>
          </section>

          <section className="preview-panel">
            <div className="preview-head">
              <span className="preview-title">运行预览</span>
              {selectedVersion ? <span className="badge live">v{selectedVersion.seq}</span> : <span className="badge">待生成</span>}
              <div className="preview-tabs">
                <button
                  className={`preview-tab ${tab === "preview" ? "active" : ""}`}
                  type="button"
                  onClick={() => setTab("preview")}
                >
                  应用
                </button>
                <button
                  className={`preview-tab ${tab === "code" ? "active" : ""}`}
                  type="button"
                  onClick={() => setTab("code")}
                  disabled={!selectedVersion}
                >
                  代码
                </button>
              </div>
              {selectedVersion && tab === "preview" ? (
                <button className="mini-btn" type="button" onClick={() => setFullscreen(true)}>
                  放大
                </button>
              ) : null}
            </div>

            {!fullscreen ? (
              tab === "code" && selectedVersion ? (
                <div className="preview-frame">
                  <pre className="code-view">{selectedVersion.html}</pre>
                </div>
              ) : (
                previewFrame
              )
            ) : null}

            <div className="preview-foot">
              {selectedVersion ? (
                <>
                  <span className="chip">v{selectedVersion.seq}</span>
                  <span className="chip">
                    {selectedVersion.lines || Math.max(1, Math.floor((selectedVersion.chars || 0) / 40))} 行
                  </span>
                  <span className="chip">{selectedVersion.model || "model"}</span>
                  {currentVersion?.id === selectedVersion.id ? <span className="chip good">当前版本</span> : null}
                </>
              ) : (
                <span>生成后这里会显示版本、代码行数和模型信息。</span>
              )}
            </div>

            {selectedVersion && currentVersion && selectedVersion.id !== currentVersion.id ? (
              <div className="version-notice">
                <span>正在查看历史版本 v{selectedVersion.seq}，当前版本是 v{currentVersion.seq}。</span>
                <button className="mini-btn" type="button" onClick={() => restoreVersion(selectedVersion.id)}>
                  恢复
                </button>
              </div>
            ) : null}

            {publishedUrl ? (
              <div className="publish-bar">
                <span className="publish-url">{publishedUrl}</span>
                <button className="mini-btn" type="button" onClick={() => copyUrl(publishedUrl)}>
                  复制
                </button>
                <a href={publishedUrl} target="_blank" rel="noreferrer">
                  打开 ↗
                </a>
              </div>
            ) : null}
          </section>
        </div>
      </main>

      {fullscreen ? (
        <div className="preview-fullscreen">
          <div className="fullscreen-head">
            <span className="preview-title">运行预览 · v{selectedVersion?.seq || ""}</span>
            <button className="ghost-btn" type="button" onClick={() => setFullscreen(false)}>
              关闭
            </button>
          </div>
          {previewFrame}
        </div>
      ) : null}

      {toast ? <div className="toast">{toast}</div> : null}
    </div>
  );
}
