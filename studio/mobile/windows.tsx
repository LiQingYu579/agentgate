import { Folder, Layers, MessagesSquare, Bot } from "lucide-react";
import { useEffect, useState, useRef } from "react";
import {
  Monitor,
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
    if (chat) await read(chat);
    else if (all.length && matchMedia("(min-width:720px)").matches)
      await read(all[0]);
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
    open({ ...result, source: t.source });
    requestAnimationFrame(() => end.current?.scrollIntoView());
  }
  const projects = [...new Set(threads.map((t) => t.project))];
  const filtered = threads.filter(
    (t) =>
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
      <div className="rail">
        <header>
          <Layers color="#138568" />
          <strong>AgentGate</strong>
        </header>
        <button
          aria-pressed={!source && !project}
          onClick={() => {
            select("");
            filter("");
            search("");
          }}
        >
          <MessagesSquare size={17} />
          全部对话<small>{threads.length}</small>
        </button>
        <h3>Agents</h3>
        {options.map((a) => (
          <button
            key={a.key}
            disabled={!a.count}
            aria-pressed={source === a.key}
            onClick={() => {
              select(a.key === source ? "" : a.key);
              filter("");
            }}
          >
            <Bot className={a.key} size={17} />
            {a.name}
            <small>{a.count}</small>
          </button>
        ))}
        <h3>项目</h3>
        {projects.map((p) => (
          <button
            key={p}
            aria-pressed={p === project}
            onClick={() => {
              filter(p === project ? "" : p);
              select("");
            }}
          >
            <Folder size={16} />
            <span>{p}</span>
          </button>
        ))}
      </div>
      <div className="inbox">
        <header>
          <Layers className="compact-brand" size={19} color="#138568" />
          <strong>{project || agents[source] || "最近对话"}</strong>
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
            {options.map((a) => (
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
        <section>
          {filtered.map((t) => (
            <button
              key={t.source + t.id}
              disabled={!!busy}
              aria-pressed={t.id === chat?.id}
              onClick={() => run("打开中", () => read(t))}
            >
              <span>
                <small>
                  <i className={t.source} />
                  {agents[t.source]}
                  <time>
                    {new Date(t.updated * 1000).toLocaleString("zh-CN", {
                      month: "numeric",
                      day: "numeric",
                      hour: "2-digit",
                      minute: "2-digit",
                    })}
                  </time>
                </small>
                <b>{t.title || "未命名对话"}</b>
                <small>{t.project}</small>
              </span>
            </button>
          ))}
          {!filtered.length && !busy && <p>没有匹配的对话</p>}
        </section>
      </div>
      <div className="reader">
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
              <button
                title="刷新对话"
                disabled={!!busy}
                onClick={() => run("刷新中", () => read(chat))}
              >
                <RefreshCw size={17} />
              </button>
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
            onSubmit={(e) => {
              e.preventDefault();
              if (!draft.trim() || busy || !chat.revision) return;
              run("正在回复", async () => {
                const result = await request("ask", {
                  source: chat.source,
                  id: chat.id,
                  text: draft,
                  revision: chat.revision,
                });
                result.source = chat.source;
                open(result);
                requestAnimationFrame(() => end.current?.scrollIntoView());
                write("");
                setThreads((prev) => [
                  result,
                  ...prev.filter((t) => t.id !== result.id),
                ]);
              });
            }}
          >
            <textarea
              rows={2}
              maxLength={12000}
              disabled={!!busy || !chat.revision}
              value={draft}
              onChange={(e) => write(e.target.value)}
              placeholder={
                chat.revision
                  ? "继续对话 · 只读模式"
                  : "上一轮未正常结束，请在电脑上检查"
              }
            />
            <button
              disabled={!!busy || !draft.trim() || !chat.revision}
              title="发送"
            >
              <ArrowUp />
            </button>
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
