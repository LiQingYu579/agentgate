import { SquarePen, Square, ImagePlus } from "lucide-react";
import {
  Folder,
  Layers,
  Users,
  Bot,
  Terminal,
  ArrowUpRight,
} from "lucide-react";
import { useEffect, useState, useRef } from "react";
import {
  FlaskConical,
  ArrowLeft,
  ArrowUp,
  RefreshCw,
  QrCode,
  Search,
  X,
  Unplug,
} from "lucide-react";
import { QRCodeSVG } from "qrcode.react";
import ReactMarkdown from "react-markdown";
import remarkGfm from "remark-gfm";
import "./windows.css";

type Thread = {
  test?: boolean;
  directory?: string;
  source: string;
  id: string;
  title: string;
  updated: number;
  project: string;
};
type Conversation = Thread & {
  before: number;
  revision?: string;
  messages: { text: string; user?: boolean }[];
};
type Pair = { url: string; fingerprint: string };
const server = (
  import.meta as ImportMeta & { env: { VITE_STUDIO_SERVER?: string } }
).env.VITE_STUDIO_SERVER;
function isTest(t: Thread) {
  return !!t.test;
}
const local = location.protocol === "http:";
const ticket = new URLSearchParams(location.hash.slice(1)).get("pair");
if (ticket) history.replaceState(null, "", "/");
async function request(
  path: string,
  data: object = {},
  key = sessionStorage.getItem("bridge"),
) {
  const response = await fetch("/bridge/" + path, {
    method: "POST",
    headers: { "X-Agentgate": "1", Authorization: "Bearer " + (key || "") },
    body: JSON.stringify(data),
  });
  if (!response.ok) throw Error(await response.text());
  return response.json();
}
export function Windows() {
  const [upgrade, setUpgrade] = useState(false);
  useEffect(() => {
    const selector = 'script[type="module"][src]';
    const current = document.querySelector(selector)?.getAttribute("src");
    async function checkVersion() {
      try {
        const response = await fetch("/", { cache: "no-store" });
        if (!response.ok) return;
        const page = new DOMParser().parseFromString(
          await response.text(),
          "text/html",
        );
        const latest = page.querySelector(selector)?.getAttribute("src");
        if (latest && current && latest !== current) setUpgrade(true);
      } catch {
        // Retry when the tab regains focus.
      }
    }
    window.addEventListener("focus", checkVersion);
    return () => window.removeEventListener("focus", checkVersion);
  }, []);
  const [source, select] = useState("");
  const [threads, setThreads] = useState<Thread[]>([]);
  const [chat, open] = useState<Conversation>();
  const [pair, setPair] = useState<Pair>();
  const [query, search] = useState("");
  const [draft, write] = useState("");
  const [busy, setBusy] = useState("");
  const [error, fail] = useState("");
  const end = useRef<HTMLDivElement>(null);
  const dialog = useRef<HTMLDialogElement>(null);
  async function run(label: string, action: () => Promise<void>) {
    setBusy(label);
    fail("");
    try {
      await action();
    } catch (e) {
      fail(e instanceof Error ? e.message : "连接失败");
    } finally {
      setBusy("");
    }
  }
  const [agents, setAgents] = useState<Record<string, string>>({});
  const [project, filter] = useState("");
  const log = useRef<HTMLElement>(null);
  const drafts = useRef(new Map<string, string>());
  const [engine, setEngine] = useState("");
  const [model, setModel] = useState("");
  const [models, setModels] = useState<string[]>([]);
  const [image, setImage] = useState("");
  const [answer, setAnswer] = useState("");
  const controller = useRef<AbortController | null>(null);
  const picker = useRef<HTMLInputElement>(null);
  const [tests, showTests] = useState(false);
  const composer = useRef<HTMLTextAreaElement>(null);
  const available = ["desktop", "cursor", "claude"];
  const directories = [
    ...new Map(
      threads
        .filter((t) => available.includes(t.source))
        .slice()
        .reverse()
        .map((t) => [t.directory || t.project, t]),
    ).values(),
  ];
  const [directory, setDirectory] = useState("");
  const target = directories.find((t) => t.id === directory) || directories[0];
  useEffect(() => {
    setModels([]);
    setModel("");
    if (!engine) return;
    let current = true;
    request("models", { source: engine })
      .then((list) => {
        if (current) setModels(list);
      })
      .catch(() => {
        if (current) fail("模型列表加载失败，可使用默认模型");
      });
    return () => {
      current = false;
    };
  }, [engine]);
  function create() {
    if (chat) drafts.current.set(chat.id, draft);
    const initial =
      directories.find(
        (t) => !project && t.directory && t.directory === chat?.directory,
      ) ||
      directories.find((t) => t.project === (project || chat?.project)) ||
      directories[0];
    if (!initial) return;
    setDirectory(initial.id);
    const preferred =
      source ||
      chat?.source ||
      localStorage.getItem("preferredAgent") ||
      "desktop";
    const agent = available.includes(preferred) ? preferred : "desktop";
    requestAnimationFrame(() => composer.current?.focus());
    setEngine(agent);
    setModel("");
    setImage("");
    fail("");
    write(drafts.current.get("") || "");
    open({
      id: "",
      project: initial.project,
      source: agent,
      updated: 0,
      title: "普通对话",
      revision: "new",
      messages: [],
      before: 0,
    });
  }
  function attach(file?: File) {
    if (!file) return;
    if (
      !["image/jpeg", "image/png"].includes(file.type) ||
      file.size > 4 * 1024 * 1024
    ) {
      fail("请选择 4 MB 以内的 PNG 或 JPEG 图片");
      return;
    }
    const reader = new FileReader();
    reader.onload = () => {
      setImage(String(reader.result));
      fail("");
    };
    reader.readAsDataURL(file);
  }
  async function send() {
    if (!chat || (!draft.trim() && !image) || busy) return;
    const abort = new AbortController();
    controller.current = abort;
    setAnswer("");
    await run("正在回复", async () => {
      try {
        const source = chat.source;
        const response = await fetch("/bridge/stream", {
          method: "POST",
          headers: {
            "X-Agentgate": "1",
            Authorization: "Bearer " + (sessionStorage.getItem("bridge") || ""),
          },
          signal: abort.signal,
          body: JSON.stringify({
            source,
            model,
            image,
            text: draft,
            id: chat.id || target.id,
            projectSource: chat.id ? "" : target.source,
            revision: chat.revision,
          }),
        });
        if (!response.ok || !response.body) throw Error(await response.text());
        const reader = response.body
          .pipeThrough(new TextDecoderStream())
          .getReader();
        let buffer = "";
        while (true) {
          const { value, done } = await reader.read();
          if (done) throw Error("连接中断，请刷新查看记录");
          buffer += value;
          const lines = buffer.split("\n");
          buffer = lines.pop()!;
          for (const line of lines) {
            const event = JSON.parse(line);
            if (event.error) throw Error(event.error);
            if (event.delta) {
              setAnswer((old) => old + event.delta);
              requestAnimationFrame(() => end.current?.scrollIntoView());
            }
            if (event.conversation) {
              const result = {
                ...event.conversation,
                source,
                directory: chat.id ? chat.directory : target.directory,
                test: chat.test,
              };
              localStorage.setItem("preferredAgent", source);
              open(result);
              if (!chat.id) {
                select("");
                filter("");
                search("");
                showTests(false);
              }
              write("");
              setImage("");
              drafts.current.delete(chat.id);
              setThreads((prev) => [
                result,
                ...prev.filter((t) => t.id !== result.id),
              ]);
              requestAnimationFrame(() => end.current?.scrollIntoView());
              return;
            }
          }
        }
      } catch (err) {
        if (abort.signal.aborted) fail("已停止，请刷新查看已保存的消息");
        else throw err;
      } finally {
        controller.current = null;
      }
    });
  }
  async function load() {
    const names: Record<string, string> = await request("sources");
    setAgents(names);
    const lists = await Promise.all(
      Object.keys(names).map(async (source) => {
        try {
          return (await request("list", { source })).map((t: Thread) => ({
            ...t,
            source,
          }));
        } catch {
          fail(names[source] + " 索引不可用");
          return [];
        }
      }),
    );
    const all: Thread[] = lists.flat().sort((a, b) => b.updated - a.updated);
    setThreads(all);
    if (chat) {
      if (chat.id) await read(chat);
    } else if (all.length && matchMedia("(min-width:720px)").matches)
      await read(all.find((t) => !isTest(t)) || all[0]);
  }
  useEffect(() => {
    document.title = "AgentGate · 对话";
    run("正在连接", async () => {
      if (!local && ticket) {
        const result = await request("connect", {}, ticket);
        sessionStorage.setItem("bridge", result.token);
      }
      await load();
    });
  }, []);
  async function read(t: Thread) {
    const result = await request("read", { id: t.id, source: t.source });
    if (chat) drafts.current.set(chat.id, draft);
    write(drafts.current.get(t.id) || "");
    setImage("");
    setModel("");
    setEngine("");
    open({ ...t, ...result, source: t.source });
    requestAnimationFrame(() => end.current?.scrollIntoView());
  }
  const projects = [...new Set(threads.map((t) => t.project))];
  const filtered = threads.filter(
    (t) =>
      tests === isTest(t) &&
      (!source || source === t.source) &&
      (!project || project === t.project) &&
      (t.title + " " + t.project + " " + agents[t.source])
        .toLowerCase()
        .includes(query.trim().toLowerCase()),
  );
  const options = Object.entries(agents)
    .map(([key, name]) => ({
      key,
      name,
      count: threads.filter((t) => t.source === key).length,
    }))
    .sort((a, b) => b.count - a.count);
  return (
    <main className={"win " + (chat ? "opened" : "")}>
      <div className="inbox">
        <header>
          <Layers size={21} color="#128572" />
          <strong>AgentGate</strong>
          {local && (
            <button
              title="配对手机"
              disabled={!!busy}
              onClick={() =>
                run("生成二维码", async () => {
                  setPair(await request("pair"));
                  dialog.current?.showModal();
                })
              }
            >
              <QrCode size={18} />
            </button>
          )}
          <button
            title="刷新对话列表"
            disabled={!!busy}
            onClick={() => run("刷新中", load)}
          >
            <RefreshCw size={17} />
          </button>
        </header>
        <nav aria-label="新建">
          <button disabled={!!busy || !target} onClick={create}>
            <SquarePen size={18} />
            新建普通对话
          </button>
          {server && (
            <>
              <a href={server + "/#/new/team"} target="_blank" rel="noreferrer">
                <Users size={17} />多 Agent 协作
                <small>{new URL(server).hostname}</small>
                <ArrowUpRight size={15} />
              </a>
              <a
                href={server + "/#/new/terminal"}
                target="_blank"
                rel="noreferrer"
              >
                <Terminal size={17} />
                远程终端<small>{new URL(server).hostname}</small>
                <ArrowUpRight size={15} />
              </a>
            </>
          )}
        </nav>
        {upgrade && (
          <button
            className="upgrade"
            disabled={!!busy}
            onClick={() => {
              if (
                (draft || [...drafts.current.values()].some(Boolean)) &&
                !confirm("重新加载会清除未发送的草稿，继续吗？")
              )
                return;
              location.reload();
            }}
          >
            <RefreshCw size={16} /> 新版本可用，重新加载
          </button>
        )}
        <label>
          <Search size={17} />
          <input
            placeholder="搜索对话、项目或 Agent"
            value={query}
            onChange={(e) => search(e.target.value)}
          />
        </label>
        <div className="filters">
          <select
            aria-label="Agent"
            value={source}
            onChange={(e) => select(e.target.value)}
          >
            <option value="">全部 Agent</option>
            {options
              .filter((a) => a.count)
              .map((a) => (
                <option key={a.key} value={a.key}>
                  {a.name} ({a.count})
                </option>
              ))}
          </select>
          <select
            aria-label="项目"
            value={project}
            onChange={(e) => filter(e.target.value)}
          >
            <option value="">全部项目</option>
            {projects.map((p) => (
              <option key={p}>{p}</option>
            ))}
          </select>
        </div>
        <div className="listhead">
          <strong>{tests ? "测试对话" : "最近对话"}</strong>
          {threads.some(isTest) && (
            <button
              aria-pressed={tests}
              onClick={() => {
                showTests(!tests);
                select("");
                filter("");
                search("");
              }}
            >
              <FlaskConical size={14} />
              {tests ? "返回最近" : "测试记录"}
            </button>
          )}
        </div>
        <section>
          {filtered.map((t) => (
            <button
              key={t.source + t.id}
              disabled={!!busy}
              aria-pressed={t.id === chat?.id}
              onClick={() => run("打开中", () => read(t))}
            >
              <span>
                <b>{t.title || "未命名对话"}</b>
                <small>
                  <time>
                    {new Date(t.updated * 1000).toLocaleString("zh-CN", {
                      month: "numeric",
                      day: "numeric",
                      hour: "2-digit",
                      minute: "2-digit",
                    })}
                  </time>
                  <i className={t.source} />
                  {agents[t.source]} · {t.project}
                </small>
              </span>
            </button>
          ))}
          {!filtered.length && !busy && <p>没有匹配的对话</p>}
        </section>
      </div>
      <div className={"reader " + (chat && !chat.id && !busy ? "fresh" : "")}>
        {chat && (
          <>
            <header>
              <button
                className="back"
                title="返回"
                onClick={() => {
                  drafts.current.set(chat.id, draft);
                  open(undefined);
                }}
                disabled={!!busy}
              >
                <ArrowLeft />
              </button>
              <strong>
                {chat.title || chat.project}
                <small>
                  {agents[chat.source]} · {chat.project}
                </small>
              </strong>
              {chat.id && (
                <button
                  title="刷新对话"
                  disabled={!!busy}
                  onClick={() => run("刷新中", () => read(chat))}
                >
                  <RefreshCw size={17} />
                </button>
              )}
            </header>
            <section ref={log}>
              {!!chat.before && (
                <button
                  disabled={!!busy}
                  onClick={() =>
                    run("加载中", async () => {
                      const page = await request("read", {
                        id: chat.id,
                        source: chat.source,
                        before: chat.before,
                      });
                      const height = log.current!.scrollHeight;
                      open({
                        ...chat,
                        before: page.before,
                        messages: [...page.messages, ...chat.messages],
                      });
                      requestAnimationFrame(() => {
                        if (log.current)
                          log.current.scrollTop +=
                            log.current.scrollHeight - height;
                      });
                    })
                  }
                >
                  加载更早消息
                </button>
              )}
              {chat.messages.map((m, i) =>
                m.user ? (
                  <div className="question" key={i}>
                    {m.text}
                  </div>
                ) : (
                  <article key={i}>
                    <ReactMarkdown
                      remarkPlugins={[remarkGfm]}
                      skipHtml
                      disallowedElements={["img", "a"]}
                      unwrapDisallowed
                    >
                      {m.text}
                    </ReactMarkdown>
                  </article>
                ),
              )}
              {busy === "正在回复" && <div className="question">{draft}</div>}
              {busy === "正在回复" && (
                <article className="live">{answer}</article>
              )}
              <div ref={end} />
            </section>
          </>
        )}

        {(error || busy) && <aside role="status">{error || busy + "…"}</aside>}
        {chat && !chat.revision && (
          <aside>仅浏览 · 此来源或当前状态暂不支持续聊</aside>
        )}
        {chat?.revision && (
          <form
            className="composer"
            onSubmit={(e) => {
              e.preventDefault();
              send();
            }}
          >
            {!chat.id && (
              <div className="context">
                <label>
                  <Folder size={16} />
                  工作文件夹
                  <select
                    aria-label="工作文件夹"
                    disabled={!!busy}
                    value={target?.id}
                    onChange={(e) => {
                      setDirectory(e.target.value);
                      open({
                        ...chat,
                        project: directories.find(
                          (t) => t.id === e.target.value,
                        )!.project,
                      });
                    }}
                  >
                    {directories.map((t) => (
                      <option key={t.id} value={t.id}>
                        {directories.some(
                          (d) => d.id !== t.id && d.project === t.project,
                        )
                          ? t.directory || t.project
                          : t.project}
                      </option>
                    ))}
                  </select>
                </label>
                <label>
                  <Bot size={16} />
                  助手
                  <select
                    aria-label="助手"
                    disabled={!!busy}
                    value={chat.source}
                    onChange={(e) => {
                      setEngine(e.target.value);
                      setModel("");
                      open({ ...chat, source: e.target.value });
                    }}
                  >
                    {available.map((k) => (
                      <option key={k} value={k}>
                        {agents[k]}
                      </option>
                    ))}
                  </select>
                </label>
              </div>
            )}
            {image && (
              <div className="attachment">
                <img src={image} alt="待发送图片" />
                <button
                  type="button"
                  title="移除图片"
                  disabled={!!busy}
                  onClick={() => setImage("")}
                >
                  <X size={16} />
                </button>
              </div>
            )}
            <textarea
              ref={composer}
              onKeyDown={(e) => {
                if (
                  e.key === "Enter" &&
                  !e.shiftKey &&
                  !e.nativeEvent.isComposing &&
                  matchMedia("(pointer:fine)").matches
                ) {
                  e.preventDefault();
                  send();
                }
              }}
              rows={2}
              maxLength={12000}
              disabled={!!busy}
              value={draft}
              onChange={(e) => write(e.target.value)}
              placeholder={chat.id ? "继续对话 · 只读模式" : "想问点什么？"}
              onPaste={(e) => {
                const f = e.clipboardData.files[0];
                if (f) {
                  e.preventDefault();
                  attach(f);
                }
              }}
            />
            <div className="tools">
              <input
                hidden
                ref={picker}
                type="file"
                accept="image/jpeg,image/png"
                onChange={(e) => {
                  attach(e.target.files?.[0]);
                  e.target.value = "";
                }}
              />
              <button
                title="添加图片"
                type="button"
                disabled={!!busy}
                onClick={() => picker.current?.click()}
              >
                <ImagePlus size={19} />
              </button>
              <select
                aria-label="模型"
                value={model}
                disabled={!!busy}
                onFocus={() => setEngine(chat.source)}
                onChange={(e) => setModel(e.target.value)}
              >
                <option value="">默认模型</option>
                {models.map((m) => (
                  <option key={m}>{m}</option>
                ))}
              </select>
              <small>只读</small>
              {busy === "正在回复" ? (
                <button
                  type="button"
                  title="停止生成"
                  key="stop"
                  onClick={(event) => {
                    event.preventDefault();
                    controller.current?.abort();
                  }}
                >
                  <Square size={16} fill="currentColor" />
                </button>
              ) : (
                <button
                  key="send"
                  title="发送"
                  disabled={!!busy || (!draft.trim() && !image)}
                >
                  <ArrowUp />
                </button>
              )}
            </div>
          </form>
        )}
      </div>
      {!chat && (busy || error) && <aside>{error || busy}</aside>}
      <dialog ref={dialog}>
        <header>
          <strong>手机配对</strong>
          <button title="关闭" onClick={() => dialog.current?.close()}>
            <X />
          </button>
        </header>
        {pair && (
          <>
            <QRCodeSVG value={pair.url} size={192} marginSize={3} />
            <p>同一局域网扫码 · 两分钟内有效</p>
            <small>临时证书 SHA-256</small>
            <code>{pair.fingerprint}</code>
            <button
              onClick={() =>
                run("正在断开", async () => {
                  await request("revoke");
                  dialog.current?.close();
                  setPair(undefined);
                })
              }
            >
              <Unplug size={17} />
              撤销配对
            </button>
          </>
        )}
      </dialog>
    </main>
  );
}
