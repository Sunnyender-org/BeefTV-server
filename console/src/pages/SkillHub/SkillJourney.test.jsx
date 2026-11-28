import React, { act } from "react";
import { createRoot } from "react-dom/client";
import { MemoryRouter, Route, Routes } from "react-router-dom";
import { test, expect } from "bun:test";
import { JSDOM } from "jsdom";
import { SubmissionEditor, MySubmissions } from "./SubmissionEditor";
import { Authorization } from "./management";
import { FileList } from "./common";

const identity = { user: { id: 7, isAdmin: true, displayName: "测试作者" } };
const service = { data: { publishingEnabled: true, capabilities: [{ id: "model.image", label: "图片理解模型" }, { id: "beeftv.canvas", label: "画布操作" }] } };
const metadata = { name: "产品分镜", description: "提供产品说明，生成分镜表", license: "CC0-1.0", versionLabel: "1.0.0", sourceUrl: "", requirements: ["beeftv.canvas"], showcase: [] };
const draft = { submissionId: "draft-1", skillId: "skill-1", status: "rejected", revision: 3, metadata, files: [{ path: "SKILL.md", size: 20 }], contentHash: "hash-current", archiveSha256: "archive-current", previewDigest: "preview-current" };

async function mounted(view, action, route = "/skills/new", pattern = "/skills/new") {
  const dom = new JSDOM("<div id='root'></div>", { url: "http://localhost" + route });
  const keys = ["window", "document", "localStorage", "sessionStorage", "IS_REACT_ACT_ENVIRONMENT"];
  const previous = Object.fromEntries(keys.map(key => [key, globalThis[key]]));
  Object.assign(globalThis, { window: dom.window, document: dom.window.document, localStorage: dom.window.localStorage, sessionStorage: dom.window.sessionStorage, IS_REACT_ACT_ENVIRONMENT: true });
  const root = createRoot(document.querySelector("#root"));
  const button = text => [...document.querySelectorAll("button")].find(node => node.textContent === text);
  try {
    await act(async () => root.render(<MemoryRouter initialEntries={[route]}><Routes><Route path={pattern} element={view} /></Routes></MemoryRouter>));
    await action({ button, dom });
  } finally {
    await act(async () => root.unmount());
    Object.assign(globalThis, previous);
    dom.window.close();
  }
}

test("disabled publishing leaves the author form read-only and sends no writes", async () => {
  const writes = [];
  await mounted(<SubmissionEditor identity={identity} service={{ data: { publishingEnabled: false, capabilities: [] } }} api={async (...args) => writes.push(args)} />, async ({ button }) => {
    expect(document.querySelector(".skill-form-grid").disabled).toBe(true);
    expect(button("保存草稿").disabled).toBe(true);
    await act(async () => button("保存草稿").click());
    expect(writes).toEqual([]);
  });
});

test("draft preserves legacy guidance, refreshes preview and publishes immediately after confirmation", async () => {
  let current = { ...draft, metadata: { ...metadata, requirements: ["beeftv.canvas", "需准备清晰图片"] }, reviewReason: "请补充输入示例" };
  const calls = [];
  const api = async (path, options = {}) => {
    calls.push({ path, ...options });
    if (options.method === "PATCH") return (current = { ...current, metadata: { ...current.metadata, ...options.body }, revision: 4 });
    if (path.endsWith("/validate")) return (current = { ...current, status: "ready_to_submit" });
    if (path.endsWith("/preview")) return { ...current, previewDigest: "new-preview" };
    if (path.endsWith("/submit")) return (current = { ...current, status: "published", releaseId: "r-new-1" });
    return current;
  };
  await mounted(<SubmissionEditor api={api} identity={identity} service={service} />, async ({ button }) => {
    expect(document.body.textContent).toContain("请补充输入示例");
    expect([...document.querySelectorAll("textarea")].some(node => node.value === "需准备清晰图片")).toBe(true);
    expect(button("检查并预览").disabled).toBe(true);
    await act(async () => button("保存草稿").click());
    expect(calls.find(call => call.method === "PATCH").body.requirements).toEqual(["beeftv.canvas"]);
    expect(calls.find(call => call.method === "PATCH").body.requirementNotes).toBe("需准备清晰图片");
    await act(async () => button("检查并预览").click());
    expect(calls.some(call => call.path.endsWith("/submit"))).toBe(false);
    expect(document.body.textContent).toContain("发布前最后确认");
    await act(async () => button("确认以上内容并发布").click());
    const submitted = calls.find(call => call.path.endsWith("/submit"));
    expect(submitted.body).toEqual({ revision: 4, previewDigest: "new-preview" });
    expect(submitted.key).toBeTruthy();
    expect(document.body.textContent).toContain("已发布到技能市场。");
    expect(document.body.textContent).toContain("发布新版本");
    expect(document.body.textContent).toContain("查看市场页面");
  }, "/skills/submissions/draft-1", "/skills/submissions/:submissionId");
});

test("published version starts a new draft without editing the prior release", async () => {
  const calls = [];
  await mounted(<SubmissionEditor api={async (path, options) => { calls.push({ path, options }); return { ...draft, status: "published" }; }} identity={identity} service={service} />, async () => {
    expect(document.body.textContent).toContain("发布新版本不会改动已发布的旧版本");
    const versionInput = [...document.querySelectorAll("input")].find(node => node.maxLength === 40);
    expect(versionInput.value).toBe("");
    expect(document.body.textContent).not.toContain("检查并预览");
    expect(calls.length).toBe(1);
    expect(calls[0].options?.method).toBeUndefined();
  }, "/skills/new?from=draft-1");
});

test("authorization page states direct-publish scope and confirmation rule", async () => {
  const api = async (path, options = {}) => {
    if (options.method === "POST" && path.endsWith("/approve")) return { status: "approved" };
    return { userCode: "CODE-1", clientName: "Codex", status: "pending" };
  };
  await mounted(<Authorization api={api} identity={identity} service={service} />, async ({ button }) => {
    expect(document.body.textContent).toContain("创建和修改你的稿件、查看状态、公开发布");
    await act(async () => button("允许这次投稿").click());
    expect(document.body.textContent).toContain("回到 AI 助手继续。每份稿件仍需你确认后才会公开发布。");
  }, "/skills/authorize?user_code=CODE-1", "/skills/authorize");
});

test("author notification section hides when empty, surfaces errors with retry, and acknowledges unlist/history notifications", async () => {
  const calls = [];
  let refreshes = 0;
  await mounted(<MySubmissions identity={identity} api={async (path, options) => { calls.push({ path, options }); return { items: [] }; }} notifications={{ data: { items: [], unreadCount: 0 } }} refreshNotifications={() => refreshes++} />, async () => {
    expect(document.body.textContent).toContain("继续完善草稿，管理已发布的版本。");
    expect(document.body.textContent).not.toContain("版本通知");
  });
  await mounted(<MySubmissions identity={identity} api={async (path, options) => { calls.push({ path, options }); return { items: [] }; }} notifications={{ error: new Error("暂时无法连接，请稍后重试。") }} refreshNotifications={() => refreshes++} />, async ({ button }) => {
    expect(document.body.textContent).toContain("版本通知");
    expect(document.body.textContent).toContain("暂时无法连接，请稍后重试。");
    await act(async () => button("重试").click());
    expect(refreshes).toBe(1);
  });
  await mounted(<MySubmissions identity={identity} api={async (path, options) => { calls.push({ path, options }); return { items: [] }; }} notifications={{ data: { items: [{ id: "review-1", submissionId: "draft-1", decision: "unlist", reason: "包内资源过期", createdAt: "2026-10-21T07:00:00Z" }], unreadCount: 1 } }} refreshNotifications={() => refreshes++} />, async ({ button }) => {
    expect(document.body.textContent).toContain("版本通知");
    expect(document.body.textContent).toContain("版本已停止分发");
    expect(document.body.textContent).toContain("包内资源过期");
    await act(async () => button("标为已读").click());
    expect(calls.at(-1).path).toBe("/notifications/review-1/read");
    expect(calls.at(-1).options.method).toBe("POST");
    expect(refreshes).toBe(2);
  });
  await mounted(<FileList files={[{ path: "SKILL.md", size: 20 }, { path: "scripts/run.py", size: 42 }]} />, async () => {
    expect(document.body.textContent).toContain("含脚本");
    expect(document.body.textContent).toContain("scripts/run.py");
  });
  await mounted(<FileList files={[{ path: "SKILL.md", size: 20 }]} />, async () => {
    expect(document.body.textContent).not.toContain("含脚本");
  });
});
