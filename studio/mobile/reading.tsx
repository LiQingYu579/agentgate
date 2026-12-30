import { Copy, Image as ImageIcon, X } from "lucide-react";
import { memo, type ReactNode, useState, useRef } from "react";
import ReactMarkdown from "react-markdown";
import remarkGfm from "remark-gfm";
export function CopyAction({ text }: { text: () => string }) {
  const [label, setLabel] = useState("复制");
  return (
    <button
      type="button"
      title={label}
      className="copy"
      onClick={async () => {
        try {
          await navigator.clipboard.writeText(text());
          setLabel("已复制");
        } catch {
          setLabel("复制失败");
        }
        setTimeout(() => setLabel("复制"), 1600);
      }}
    >
      {label === "复制" ? <Copy size={15} /> : label}
    </button>
  );
}
function Code({ children }: { children?: ReactNode }) {
  const ref = useRef<HTMLPreElement>(null);
  return (
    <details className="snippet" open>
      <summary>代码</summary>
      <CopyAction text={() => ref.current?.textContent || ""} />
      <pre ref={ref}>{children}</pre>
    </details>
  );
}
export const Markdown = memo(({ text }: { text: string }) => (
  <ReactMarkdown
    remarkPlugins={[remarkGfm]}
    components={{ pre: Code }}
    skipHtml
    disallowedElements={["img", "a"]}
    unwrapDisallowed
  >
    {text}
  </ReactMarkdown>
));
export function Photos({ load }: { load: () => Promise<string[]> }) {
  const [photos, setPhotos] = useState<string[]>([]);
  const [label, setLabel] = useState("查看图片");
  const dialog = useRef<HTMLDialogElement>(null);
  return (
    <>
      <button
        onClick={async () => {
          try {
            setLabel("加载中…");
            const images = await load();
            if (!images?.length) throw Error();
            setPhotos(images);
            dialog.current?.showModal();
            setLabel("查看图片");
          } catch {
            setLabel("无法加载，重试");
          }
        }}
      >
        <ImageIcon size={16} />
        {label}
      </button>
      <dialog className="photos" ref={dialog} onClose={() => setPhotos([])}>
        <button title="关闭图片" onClick={() => dialog.current?.close()}>
          <X />
        </button>
        {photos.map((photo, i) => (
          <img key={i} src={photo} alt="消息附件" />
        ))}
      </dialog>
    </>
  );
}
