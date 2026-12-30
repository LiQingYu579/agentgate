import { useEffect, useRef, useState } from "react";
import { createRoot } from "react-dom/client";
import Markdown from "react-markdown";
import gfm from "remark-gfm";
import {
  Layers,
  PanelLeft,
  PanelRight,
  Folder,
  FileText,
  MessageSquare,
  SquarePen,
  Search,
  GitBranch,
  ArrowUp,
  Square,
  Paperclip,
  ChevronRight,
  X,
  ExternalLink,
  Terminal,
  Files,
  Copy,
  Check,
} from "lucide-react";
import "./style.css";

type Project = { Revision: string; Branch: string; Files: string[] };
type Message = { role: string; text: string };
type Thread = {
  id: string;
  draft: string;
  file: string;
  messages: Message[];
  status: string;
};
const blank = (): Thread => ({
  id: crypto.randomUUID(),
  draft: "",
  file: "",
  messages: [],
  status: "",
});
const label = (thread: Thread) => thread.messages[0]?.text || "新对话";

function Tree({
  paths,
  open,
  prefix = "",
}: {
  paths: string[];
  open: (p: string) => void;
  prefix?: string;
}) {
  const folders = new Map<string, string[]>();
  const files: string[] = [];
  for (const path of paths) {
    const relative = path.slice(prefix.length);
    const slash = relative.indexOf("/");
    if (slash < 0) {
      files.push(path);
      continue;
    }
    const dir = relative.slice(0, slash);
    if (!folders.has(dir)) folders.set(dir, []);
    folders.get(dir)!.push(path);
  }
  return (
    <>
      {Array.from(folders, ([name, children]) => (
        <details key={name}>
          <summary>
            <ChevronRight />
            <Folder />
            {name}
          </summary>
          <Tree paths={children} prefix={prefix + name + "/"} open={open} />
        </details>
      ))}
      {files.map((path) => (
        <button key={path} title={path} onClick={() => open(path)}>
          <FileText />
          <span>{path.slice(prefix.length)}</span>
        </button>
      ))}
    </>
  );
}

function App({ project }: { project: Project }) {
  const [threads, setThreads] = useState(() => [blank()]);
  const [id, select] = useState(threads[0].id);
  const current = threads.find((t) => t.id === id)!;
  const [pane, setPane] = useState("");
  const [closed, setClosed] = useState({ sessions: false, files: false });
  const [path, setPath] = useState("");
  const [code, setCode] = useState("");
  const [error, setError] = useState("");
  const [query, setQuery] = useState("");
  const [copied, setCopied] = useState(false);
  const requests = useRef(new Map<string, AbortController>());
  const input = useRef<HTMLTextAreaElement>(null);
  const end = useRef<HTMLDivElement>(null);
  const change = (fn: (t: Thread) => Thread) =>
    setThreads((rows) => rows.map((t) => (t.id === id ? fn(t) : t)));
  function toggle(side: "sessions" | "files") {
    if (matchMedia("(max-width:900px)").matches)
      setPane(pane === side ? "" : side);
    else setClosed((previous) => ({ ...previous, [side]: !previous[side] }));
  }
  function pick(key: string) {
    select(key);
    setPane("");
  }
  function create() {
    const row = blank();
    setThreads((rows) => [row, ...rows]);
    pick(row.id);
    input.current?.focus();
  }
  useEffect(() => {
    setCode("");
    setError("");
    setCopied(false);
    if (!path) return;
    const ctrl = new AbortController();
    fetch("/api/file?path=" + encodeURIComponent(path), { signal: ctrl.signal })
      .then(async (r) => {
        const text = await r.text();
        if (!ctrl.signal.aborted) (r.ok ? setCode : setError)(text);
      })
      .catch((e) => {
        if (!ctrl.signal.aborted) setError(String(e));
      });
    return () => ctrl.abort();
  }, [path]);
  useEffect(() => {
    end.current?.scrollIntoView({ block: "nearest" });
  }, [id, current.messages]);
  async function send() {
    const question = current.draft.trim();
    if (!question || requests.current.has(id)) return;
    const ctrl = new AbortController();
    requests.current.set(id, ctrl);
    const messages = [...current.messages, { role: "user", text: question }];
    change((t) => ({ ...t, messages, status: "正在连接 Codex" }));
    try {
      const response = await fetch("/api/chat", {
        method: "POST",
        signal: ctrl.signal,
        headers: { "Content-Type": "application/json", "X-Studio": "1" },
        body: JSON.stringify({
          question,
          file: current.file,
          history: current.messages.slice(-8),
        }),
      });
      if (!response.ok || !response.body) throw Error(await response.text());
      const reader = response.body
        .pipeThrough(new TextDecoderStream())
        .getReader();
      let buffer = "";
      while (true) {
        const chunk = await reader.read();
        if (chunk.done) throw Error("连接中断");
        const lines = (buffer + chunk.value).split("\n");
        buffer = lines.pop()!;
        for (const line of lines) {
          const { kind, text } = JSON.parse(line);
          if (kind === "error") throw Error(text);
          if (kind === "status") change((t) => ({ ...t, status: text }));
          if (kind === "answer")
            change((t) => ({
              ...t,
              messages: [...t.messages, { role: "assistant", text }],
            }));
          if (kind === "done") {
            change((t) => ({ ...t, status: "", draft: "", file: "" }));
            return;
          }
        }
      }
    } catch (e) {
      change((t) => ({
        ...t,
        status: "",
        messages: [
          ...current.messages,
          {
            role: "error",
            text: ctrl.signal.aborted
              ? "已停止，问题保留在输入框。"
              : String(e),
          },
        ],
      }));
    } finally {
      requests.current.delete(id);
    }
  }
  const busy = !!current.status;
  return (
    <main
      className={[
        pane,
        closed.sessions ? "no-sessions" : "",
        closed.files ? "no-files" : "",
      ].join(" ")}
    >
      <aside className="left">
        <header>
          <Layers className="green" />
          <b>AgentGate</b>
          <button className="mobile" title="关闭" onClick={() => setPane("")}>
            <X />
          </button>
        </header>
        <button className="new" onClick={create}>
          <SquarePen />
          新对话
        </button>
        <a
          target="_blank"
          rel="noreferrer"
          href="http://10.1.130.42:8080/#/board"
        >
          <Layers />
          协作任务
          <ExternalLink />
        </a>
        <h3>工作空间</h3>
        <div className="repo">
          <Folder />
          AgentGate
        </div>
        <nav>
          {threads.map((t) => (
            <button
              key={t.id}
              className={id === t.id ? "active" : ""}
              onClick={() => pick(t.id)}
            >
              <MessageSquare />
              <span>{label(t)}</span>
              {t.status && <i />}
            </button>
          ))}
        </nav>
        <footer>
          <GitBranch />
          <span>{project.Branch}</span>
        </footer>
      </aside>
      <section className="center">
        <header>
          <button title="会话" onClick={() => toggle("sessions")}>
            <PanelLeft />
          </button>
          <span>{label(current)}</span>
          <button title="文件" onClick={() => toggle("files")}>
            <PanelRight />
          </button>
        </header>
        <article>
          {!current.messages.length && (
            <div className="welcome">
              <Terminal className="green" />
              <h1>AgentGate</h1>
              <small>
                {project.Branch} · {project.Revision.slice(0, 8)}
              </small>
              {[
                "梳理这个项目的目录和启动流程",
                "解释任务从派工到评审的完整流程",
                "分析手机端的草稿恢复逻辑",
              ].map((q) => (
                <button
                  key={q}
                  onClick={() => {
                    change((t) => ({ ...t, draft: q }));
                    input.current?.focus();
                  }}
                >
                  <ChevronRight />
                  {q}
                </button>
              ))}
            </div>
          )}
          {current.messages.map((m, i) => (
            <div key={i} className={m.role}>
              {m.role === "assistant" ? (
                <Markdown remarkPlugins={[gfm]} skipHtml>
                  {m.text}
                </Markdown>
              ) : (
                m.text
              )}
            </div>
          ))}
          <div role="status">{current.status}</div>
          <div ref={end} />
        </article>
        <div className="compose">
          {current.file && (
            <button
              disabled={busy}
              onClick={() => change((t) => ({ ...t, file: "" }))}
            >
              <FileText />
              <span>{current.file}</span>
              <X />
            </button>
          )}
          <textarea
            ref={input}
            placeholder="询问项目或代码…"
            readOnly={busy}
            value={busy ? "" : current.draft}
            onChange={(e) => {
              const draft = e.target.value;
              change((t) => ({ ...t, draft }));
            }}
            onKeyDown={(e) => {
              if (
                e.key === "Enter" &&
                !e.shiftKey &&
                !e.nativeEvent.isComposing &&
                matchMedia("(pointer:fine)").matches
              ) {
                e.preventDefault();
                void send();
              }
            }}
          />
          <footer>
            <button
              title="浏览项目文件"
              onClick={() => {
                setPath("");
                setClosed((previous) => ({ ...previous, files: false }));
                if (matchMedia("(max-width:900px)").matches) setPane("files");
              }}
            >
              <Paperclip />
            </button>
            Codex · 只读
            <button
              title={busy ? "停止" : "发送"}
              className="send"
              disabled={!busy && !current.draft.trim()}
              onClick={() =>
                busy ? requests.current.get(id)?.abort() : void send()
              }
            >
              {busy ? <Square /> : <ArrowUp />}
            </button>
          </footer>
        </div>
      </section>
      <aside className="right">
        <header>
          <Files />
          <b>{path ? "文件预览" : "项目文件"}</b>
          <small>{project.Files.length}</small>
          <button className="mobile" title="关闭" onClick={() => setPane("")}>
            <X />
          </button>
        </header>
        {path ? (
          <>
            <div className="tools">
              <button title="返回目录" onClick={() => setPath("")}>
                <X />
              </button>
              <span title={path}>{path}</span>
              <button
                title="复制内容"
                disabled={!code}
                onClick={async () => {
                  try {
                    await navigator.clipboard.writeText(code);
                    setCopied(true);
                  } catch {
                    setError("请手动复制");
                  }
                }}
              >
                {copied ? <Check /> : <Copy />}
              </button>
            </div>
            {error && <p>{error}</p>}
            <pre>{code}</pre>
            <button
              className="attach"
              disabled={busy || !code || new Blob([code]).size > 64000}
              onClick={() => {
                change((t) => ({ ...t, file: path }));
                setPane("");
                input.current?.focus();
              }}
            >
              <Paperclip />
              {new Blob([code]).size > 64000
                ? "文件超过 64 KB"
                : "附到当前问题"}
            </button>
          </>
        ) : (
          <>
            <label>
              <Search />
              <input
                type="search"
                value={query}
                onChange={(e) => setQuery(e.target.value)}
                placeholder="搜索文件或路径"
              />
            </label>
            <nav>
              {query ? (
                project.Files.filter((p) =>
                  p.toLowerCase().includes(query.toLowerCase()),
                ).map((p) => (
                  <button key={p} title={p} onClick={() => setPath(p)}>
                    <FileText />
                    <span>{p}</span>
                  </button>
                ))
              ) : (
                <Tree paths={project.Files} open={setPath} />
              )}
            </nav>
          </>
        )}
      </aside>
    </main>
  );
}

const root = createRoot(document.getElementById("root")!);
fetch("/api/project")
  .then((r) => r.json())
  .then((project) => root.render(<App project={project} />))
  .catch(() => root.render("项目加载失败，请刷新重试。"));
