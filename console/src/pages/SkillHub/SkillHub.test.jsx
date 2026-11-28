import React, { act } from "react";
import { createRoot } from "react-dom/client";
import { MemoryRouter, Route, Routes } from "react-router-dom";
import { test, expect } from "bun:test";
import { JSDOM } from "jsdom";
import SkillHub from "./SkillHub";

test("fixed-version detail keeps pending, failure and unsupported distinct and ignores stale discovery", async () => {
  const dom = new JSDOM("<div id='root'></div>", { url: "http://localhost/skills/fixture" });
  const keys = ["window", "document", "localStorage", "sessionStorage", "IS_REACT_ACT_ENVIRONMENT", "fetch"];
  const original = Object.fromEntries(keys.map((key) => [key, globalThis[key]]));
  Object.assign(globalThis, { window: dom.window, document: dom.window.document, localStorage: dom.window.localStorage, sessionStorage: dom.window.sessionStorage, IS_REACT_ACT_ENVIRONMENT: true });
  const base = { skillId: "fixture", name: "分镜方法", description: "测试版本", author: "验收", requirements: ["beeftv.canvas"], files: [], showcase: [], license: "CC0-1.0" };
  const releases = [ { ...base, releaseId: "r1", versionLabel: "1.0" }, { ...base, releaseId: "r2", versionLabel: "2.0" } ];
  const pending = new Map();
  let calls = 0;
  globalThis.fetch = (path) => {
    const url = new URL(path, "http://localhost");
    if (url.pathname.endsWith("/availability")) return Promise.resolve(Response.json({ success: true, data: { publishingEnabled: true, capabilities: [] } }));
    if (url.pathname.endsWith("/notifications")) return Promise.resolve(Response.json({ success: true, data: { items: [], unreadCount: 0 } }));
    if (url.pathname.endsWith("/session")) return Promise.resolve(Response.json({ success: true, data: { userId: 42 } }));
    if (url.pathname.endsWith("/skills/fixture")) return Promise.resolve(Response.json({ success: true, data: { releases } }));
    if (url.pathname.endsWith("/discovery")) {
      calls++;
      return new Promise((resolve) => pending.set(`${url.pathname.split("/").at(-2)}:${url.searchParams.get("target")}`, resolve));
    }
    throw new Error(`Unexpected request ${path}`);
  };
  const root = createRoot(document.querySelector("#root"));
  const response = (release, status, reasons = []) => Response.json({ success: true, data: { release, compatibility: { status, reasons }, verification: "unverified" } });
  const resolve = async (key, value) => { await act(async () => { pending.get(key)(value); }); };
  const installLink = () => document.querySelector("a[href^='beeftv:']");
  try {
    await act(async () => { root.render(<MemoryRouter initialEntries={["/skills/fixture?release=r1"]}><Routes><Route path="/skills/*" element={<SkillHub />} /></Routes></MemoryRouter>); });
    expect(calls).toBe(3);
    expect(document.body.textContent).toContain("正在检查 BeefTV 使用条件");
    expect(installLink()).toBeNull();
    await resolve("r1:beeftv", Response.json({ success: false, data: { release: releases[0] }, message: "暂不可用" }, { status: 503 }));
    expect(document.body.textContent).toContain("重新检查");
    expect(installLink()).toBeNull();
    expect(document.querySelectorAll(".skill-compatibility-status")[1].textContent).toContain("正在检查");
    await act(async () => { [...document.querySelectorAll("button")].find((button) => button.textContent === "重新检查").click(); });
    expect(calls).toBe(6);
    await resolve("r1:beeftv", response(releases[0], "unsupported", ["missing_capability:video.understand"]));
    expect(document.body.textContent).toContain("暂不能在 BeefTV 中使用");
    expect(installLink()).toBeNull();
    await act(async () => {
      const select = document.querySelector("select");
      select.value = "r2";
      select.dispatchEvent(new dom.window.Event("change", { bubbles: true }));
    });
    expect(calls).toBe(9);
    expect(document.body.textContent).not.toContain("暂不能在 BeefTV 中使用");
    expect(installLink()).toBeNull();
    // Simulate a client that resolves despite AbortSignal. The previous release must not win.
    await resolve("r1:codex", response(releases[0], "unsupported", ["missing_capability:beeftv.canvas"]));
    expect(document.querySelectorAll(".skill-compatibility-status")[1].textContent).toContain("正在检查");
    await resolve("r2:beeftv", response(releases[1], "supported"));
    expect(installLink().href).toContain("version=r2");
    expect(document.body.textContent).toContain("打开 BeefTV 侧栏“技能”，搜索“分镜方法”并确认版本后安装。");
    expect(document.body.textContent).toContain("也可下载此版本 ZIP，在“技能”页面点击“导入文件”。");
    expect(document.body.textContent).not.toContain("在 BeefTV 中粘贴链接");
    expect(document.body.textContent).toContain("复制分享链接");
    expect([...document.querySelectorAll("a[download]")].some(link => link.href.endsWith("/releases/r2/archive"))).toBe(true);
    expect(document.body.textContent).toContain("满足使用条件");
    expect(document.body.textContent).not.toContain("尚未实测");
    expect(document.body.textContent).not.toContain("试用记录");
    await resolve("r2:codex", Response.json({ success: false, message: "服务暂不可用" }, { status: 503 }));
    expect(document.body.textContent).toContain("检查失败");
    expect(document.body.textContent).toContain("重新检查");
    expect(document.querySelectorAll(".skill-compatibility-status")[1].textContent).not.toContain("缺少所需能力");
    await resolve("r2:claude-code", response(releases[1], "unverified", ["client_version_not_checked"]));
    expect(document.body.textContent).toContain("请在客户端确认版本是否满足要求。");
    expect(document.querySelector(".skill-footer-legal")).toBeNull();
  } finally {
    await act(async () => root.unmount());
    Object.assign(globalThis, original);
    dom.window.close();
  }
});

test("SkillHub footer shows ICP filing line only on beeftv.cn hosts", async () => {
  for (const [url, expectICP] of [
    ["https://beeftv.cn/skills", true],
    ["https://www.beeftv.cn/skills", true],
    ["https://beeftv.app/skills", false],
  ]) {
    const dom = new JSDOM("<div id='root'></div>", { url });
    const keys = ["window", "document", "localStorage", "sessionStorage", "IS_REACT_ACT_ENVIRONMENT", "fetch"];
    const original = Object.fromEntries(keys.map((key) => [key, globalThis[key]]));
    Object.assign(globalThis, { window: dom.window, document: dom.window.document, localStorage: dom.window.localStorage, sessionStorage: dom.window.sessionStorage, IS_REACT_ACT_ENVIRONMENT: true });
    globalThis.fetch = (path) => {
      const target = new URL(path, url);
      if (target.pathname.endsWith("/availability")) return Promise.resolve(Response.json({ success: true, data: { publishingEnabled: true, capabilities: [] } }));
      if (target.pathname.endsWith("/notifications")) return Promise.resolve(Response.json({ success: true, data: { items: [], unreadCount: 0 } }));
      if (target.pathname.endsWith("/session")) return Promise.resolve(Response.json({ success: true, data: { userId: 0 } }));
      if (target.pathname.endsWith("/catalog")) return Promise.resolve(Response.json({ success: true, data: { items: [], total: 0, page: 1, pageSize: 12 } }));
      return Promise.resolve(Response.json({ success: true, data: {} }));
    };
    const root = createRoot(document.querySelector("#root"));
    try {
      await act(async () => { root.render(<MemoryRouter initialEntries={["/skills"]}><Routes><Route path="/skills/*" element={<SkillHub />} /></Routes></MemoryRouter>); });
      const icpLink = document.querySelector(".skill-footer-legal a[href='https://beian.miit.gov.cn/']");
      if (expectICP) {
        expect(icpLink?.textContent).toBe("沪ICP备2026063390号-1");
        expect(document.querySelector(".skill-footer-legal")?.textContent).toContain("上海博文思智能科技有限公司");
      } else {
        expect(icpLink).toBeNull();
        expect(document.querySelector(".skill-footer-legal")).toBeNull();
      }
    } finally {
      await act(async () => root.unmount());
      Object.assign(globalThis, original);
      dom.window.close();
    }
  }
});
