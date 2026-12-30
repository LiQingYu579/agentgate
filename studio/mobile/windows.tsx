import { useEffect, useState, useRef } from "react";
import {
  Monitor,
  ArrowLeft,
  ArrowUp,
  RefreshCw,
  QrCode,
  Search,
  ChevronRight,
  X,
  Unplug,
} from "lucide-react";
import { QRCodeSVG } from "qrcode.react";
import ReactMarkdown from "react-markdown";
import remarkGfm from "remark-gfm";
import "./windows.css";

type Thread = { id: string; title: string; updated: number; project: string };
type Conversation = Thread & {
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
  const [source, select] = useState("desktop");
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
  async function load(next = source) {
    if (next !== source) {
      select(next);
      setThreads([]);
      search("");
    }
    setThreads(await request("list", { source: next }));
  }
  useEffect(() => {
    document.title = "Windows · AgentGate";
    run("正在连接电脑", async () => {
      if (!local && ticket) {
        const result = await request("connect", {}, ticket);
        sessionStorage.setItem("bridge", result.token);
      }
      await load();
    });
  }, []);
  useEffect(() => {
    if (chat) end.current?.scrollIntoView();
  }, [chat, busy]);
  async function read(id: string) {
    open(await request("read", { source, id }));
  }
  const filtered = threads.filter((t) =>
    (t.title + " " + t.project)
      .toLowerCase()
      .includes(query.trim().toLowerCase()),
  );
  return (
    <main className="win">
      <header>
        {chat ? (
          <button
            title="返回对话列表"
            disabled={!!busy}
            onClick={() => {
              open(undefined);
              write("");
              fail("");
            }}
          >
            <ArrowLeft />
          </button>
        ) : (
          <Monitor />
        )}
        <strong>{chat ? chat.title || chat.project : "Windows 对话"}</strong>
        {local && !chat && (
          <button
            title="配对手机"
            onClick={() =>
              run("正在生成二维码", async () => {
                setPair(await request("pair"));
                dialog.current?.showModal();
              })
            }
            disabled={!!busy}
          >
            <QrCode />
            配对手机
          </button>
        )}
        <button
          title="刷新"
          disabled={!!busy}
          onClick={() => run("正在刷新", () => (chat ? read(chat.id) : load()))}
        >
          <RefreshCw size={18} />
        </button>
      </header>
      {!chat ? (
        <>
          <div className="sources">
            {Object.entries({
              desktop: "Codex 桌面版",
              cursor: "Cursor · Codex",
            }).map(([id, name]) => (
              <button
                key={id}
                aria-pressed={source === id}
                disabled={!!busy}
                onClick={() => run("正在读取对话", () => load(id))}
              >
                {name}
              </button>
            ))}
          </div>
          <label>
            <Search size={18} />
            <input
              placeholder="搜索对话或项目"
              value={query}
              onChange={(e) => search(e.target.value)}
            />
          </label>
          <section>
            {filtered.map((t) => (
              <button
                key={t.id}
                disabled={!!busy}
                onClick={() => run("正在打开对话", () => read(t.id))}
              >
                <span>
                  <b>{t.title || "未命名对话"}</b>
                  <small>
                    {t.project} ·{" "}
                    {new Date(t.updated * 1000).toLocaleString("zh-CN", {
                      month: "short",
                      day: "numeric",
                      hour: "2-digit",
                      minute: "2-digit",
                    })}
                  </small>
                </span>
                <ChevronRight size={16} />
              </button>
            ))}
            {!busy && !error && !filtered.length && <p>暂无匹配的对话</p>}
          </section>
        </>
      ) : (
        <section key={chat.id}>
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
      )}
      {(error || busy) && <aside role="status">{error || busy + "…"}</aside>}
      {chat && (
        <form
          onSubmit={(e) => {
            e.preventDefault();
            if (!draft.trim() || busy || !chat.revision) return;
            run("正在回复", async () => {
              const result = await request("ask", {
                source,
                id: chat.id,
                text: draft,
                revision: chat.revision,
              });
              open(result);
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
