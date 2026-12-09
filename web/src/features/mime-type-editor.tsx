import { useState } from "react"
import { FieldDescription } from "@/components/ui/field"
import { Select, SelectContent, SelectGroup, SelectItem, SelectSeparator, SelectTrigger, SelectValue } from "@/components/ui/select"

const imageTypes = [
  { value: "image/jpeg", label: "JPEG" },
  { value: "image/png", label: "PNG" },
  { value: "image/gif", label: "GIF" },
  { value: "image/webp", label: "WebP" },
]

const fileTypes = [
  { value: "application/pdf", label: "PDF" },
  { value: "application/zip", label: "ZIP" },
  { value: "application/gzip", label: "GZIP" },
  { value: "application/x-7z-compressed", label: "7-Zip" },
  { value: "application/x-rar-compressed", label: "RAR" },
  { value: "application/vnd.openxmlformats-officedocument.wordprocessingml.document", label: "Word (.docx)" },
  { value: "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet", label: "Excel (.xlsx)" },
  { value: "application/vnd.openxmlformats-officedocument.presentationml.presentation", label: "PowerPoint (.pptx)" },
  { value: "text/plain", label: "纯文本" },
  { value: "text/markdown", label: "Markdown (.md)" },
  { value: "text/csv", label: "CSV" },
  { value: "application/json", label: "JSON" },
  { value: "video/*", label: "视频（所有格式）" },
  { value: "audio/*", label: "音频（所有格式）" },
  { value: "image/*", label: "图片（所有格式）" },
]

export function MIMETypeEditor({ id, kind, value, pending, onChange }: {
  id: string
  kind: "image" | "file"
  value: string
  pending: boolean
  onChange: (value: string) => void
}) {
  const [configured] = useState(() => [...new Set(value.split(",").map((type) => type.trim()).filter(Boolean))])
  const [selected, setSelected] = useState(() =>
    kind === "image" && !value.trim() ? imageTypes.map((type) => type.value) : configured,
  )
  const preset = kind === "image" ? imageTypes : fileTypes
  const extra = configured
    .filter((type) => (type !== "*" || kind === "image") && !preset.some((option) => option.value === type))
    .map((type) => ({ value: type, label: type }))
  const options = [...preset, ...extra]
  const allOption = { value: "*", label: "所有文件类型" }
  const allowAll = kind === "file" && selected.includes(allOption.value)
  const selection = allowAll ? [allOption.value, ...options.map((option) => option.value)] : selected
  const labels = options.filter((option) => selected.includes(option.value)).map((option) => option.label)
  // An empty image setting enables every supported image type on the server.
  const canSave = kind === "file" || selected.length > 0

  function changeSelection(next: string[]) {
    // While the wildcard is active, the other selections only reflect its effect.
    const types = allowAll ? selected.filter((type) => type !== allOption.value) : next
    setSelected(types)
    onChange(kind === "file" && types.includes(allOption.value) ? allOption.value : types.join(","))
  }

  const summary = allowAll ? allOption.label : labels.slice(0, 2).join("、")
  const remaining = !allowAll && labels.length > 2 ? `+${labels.length - 2}` : ""
  const description = !canSave ? "请至少选择一种图片类型。"
    : kind === "file" && !selected.length ? "未选择任何类型，保存后将暂停文件上传。" : ""

  return (
    <div className="flex min-w-0 flex-col gap-2">
      <Select<string, true> multiple modal={false} value={selection} disabled={pending} onValueChange={changeSelection}>
        <SelectTrigger id={id} aria-describedby={description ? id + "-description" : undefined} className="w-full min-w-0">
          <SelectValue className="min-w-0" title={allowAll ? summary : labels.join("、")} placeholder="选择类型">
            {summary ? (
              <>
                <span className="truncate">{summary}</span>
                {remaining ? <span className="shrink-0 text-xs text-muted-foreground">{remaining}</span> : null}
              </>
            ) : "选择类型"}
          </SelectValue>
        </SelectTrigger>
        <SelectContent align="start" alignItemWithTrigger={false}>
          {kind === "file" ? (
            <>
              <SelectGroup>
                <SelectItem value={allOption.value}>{allOption.label}</SelectItem>
              </SelectGroup>
              <SelectSeparator className="mx-1" />
            </>
          ) : null}
          <SelectGroup>
            {options.map((option) => (
              <SelectItem key={option.value} value={option.value} label={option.label} title={option.value} disabled={allowAll}>
                <span className="min-w-0 whitespace-normal [overflow-wrap:anywhere]">{option.label}</span>
              </SelectItem>
            ))}
          </SelectGroup>
        </SelectContent>
      </Select>
      {description ? <FieldDescription id={id + "-description"}>{description}</FieldDescription> : null}
    </div>
  )
}
