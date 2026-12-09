import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query"
import { Link } from "@tanstack/react-router"
import { Download, Files, Upload } from "lucide-react"
import { useState } from "react"
import { Alert, AlertDescription } from "@/components/ui/alert"
import { AlertDialog, AlertDialogAction, AlertDialogCancel, AlertDialogContent, AlertDialogDescription, AlertDialogFooter, AlertDialogHeader, AlertDialogTitle } from "@/components/ui/alert-dialog"
import { Button, buttonVariants } from "@/components/ui/button"
import { Card, CardContent, CardHeader, CardTitle } from "@/components/ui/card"
import { Empty, EmptyHeader, EmptyMedia, EmptyTitle } from "@/components/ui/empty"
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table"
import { ErrorNotice, formatBytes, Loading } from "@/components/workspace-ui"
import { api, loginSettingsQuery, sessionQuery } from "@/lib/api"
import { FileShares } from "./file-shares"

interface LibraryFile {
  id: number
  filename: string
  mime_type: string
  file_size: number
  bucket_id: number
  s3_bucket?: string
  s3_key?: string
  created_at: string
}

interface LibraryPage {
  files: LibraryFile[]
  total: number
  page: number
  total_pages: number
}

export function FileLibrary() {
  const user = useQuery(sessionQuery).data
  const demo = useQuery(loginSettingsQuery).data?.demo_read_only === true
  return (
    <>
      <div className="flex flex-wrap items-end justify-between gap-4">
        <h1 className="text-3xl font-semibold tracking-tight sm:text-4xl">文件库</h1>
        {user && user.role !== 2 && !demo ? (
          <Link to="/" search={{ mode: "private" }} className={buttonVariants({ variant: "outline" })}>
            <Upload data-icon="inline-start" aria-hidden="true" />上传文件
          </Link>
        ) : null}
      </div>
      {user?.role === 2 ? <Alert><AlertDescription>请登录正式账号访问文件库。</AlertDescription></Alert> : null}
      {user && user.role !== 2 ? <Library key={user.id} userID={user.id} demo={demo} /> : null}
    </>
  )
}

const uploadedDate = new Intl.DateTimeFormat("zh-CN", { dateStyle: "medium" })

function Library({ userID, demo }: { userID: number; demo: boolean }) {
  const queryClient = useQueryClient()
  const [page, setPage] = useState(1)
  const [shareFile, setShareFile] = useState<LibraryFile>()
  const [deleteFile, setDeleteFile] = useState<LibraryFile>()
  const queryKey = ["files", userID] as const
  const list = useQuery({
    queryKey: [...queryKey, page],
    queryFn: ({ signal }) => api<LibraryPage>("/files?page=" + page, { signal }),
  })
  function refreshFiles() {
    return Promise.all([
      queryClient.invalidateQueries({ queryKey }),
      queryClient.invalidateQueries({ queryKey: ["dashboard"] }),
    ])
  }
  const removal = useMutation({
    mutationFn: (id: number) => api("/files/" + id, { method: "DELETE" }),
    onSuccess: async () => {
      setDeleteFile(undefined)
      if (page > 1 && list.data?.files.length === 1) setPage(page - 1)
      await refreshFiles()
    },
  })
  const data = list.data
  return (
    <>
      <Card>
        <CardHeader><CardTitle><h2>我的文件{data ? " · " + data.total : ""}</h2></CardTitle></CardHeader>
        <CardContent className="flex flex-col gap-4">
          {list.isPending ? <Loading>正在读取文件</Loading> : null}
          {list.isError ? <ErrorNotice error={list.error} retry={() => void list.refetch()} /> : null}
          {data?.files.length ? (
            <Table>
              <TableHeader>
                <TableRow>
                  <TableHead>文件名</TableHead>
                  <TableHead>大小</TableHead>
                  <TableHead>上传日期</TableHead>
                  <TableHead className="text-right">操作</TableHead>
                </TableRow>
              </TableHeader>
              <TableBody>
                {data.files.map((file) => (
                  <TableRow key={file.id}>
                    <TableCell className="min-w-40 max-w-64 whitespace-normal">
                      <span className="block break-all font-medium">{file.s3_key ?? file.filename}</span>
                      <span className="break-all text-xs text-muted-foreground">{file.s3_bucket ? `S3 · ${file.s3_bucket} · ` : ""}{file.mime_type}</span>
                    </TableCell>
                    <TableCell>{formatBytes(file.file_size)}</TableCell>
                    <TableCell>{uploadedDate.format(new Date(file.created_at))}</TableCell>
                    <TableCell>
                      <div className="flex justify-end gap-1">
                        <a className={buttonVariants({ variant: "ghost", size: "sm" })} href={"/api/files/" + file.id + "/download"} download>
                          <Download data-icon="inline-start" aria-hidden="true" />下载
                        </a>
                        {!demo ? <Button variant="ghost" size="sm" onClick={() => setShareFile(file)}>分享</Button> : null}
                        {!demo ? <Button variant="ghost" size="sm" onClick={() => { removal.reset(); setDeleteFile(file) }}>删除</Button> : null}
                      </div>
                    </TableCell>
                  </TableRow>
                ))}
              </TableBody>
            </Table>
          ) : data ? (
            <Empty><EmptyHeader>
              <EmptyMedia variant="icon"><Files aria-hidden="true" /></EmptyMedia>
              <EmptyTitle>暂无文件</EmptyTitle>
            </EmptyHeader></Empty>
          ) : null}
          {data && (page > 1 || data.total_pages > 1) ? (
            <div className="flex items-center justify-end gap-3">
              <Button variant="outline" size="sm" disabled={page <= 1} onClick={() => setPage(page - 1)}>上一页</Button>
              <span className="text-sm text-muted-foreground">{data.page} / {Math.max(data.total_pages, 1)}</span>
              <Button variant="outline" size="sm" disabled={page >= data.total_pages} onClick={() => setPage(page + 1)}>下一页</Button>
            </div>
          ) : null}
        </CardContent>
      </Card>
      {shareFile ? <FileShares fileID={shareFile.id} filename={shareFile.filename} userID={userID} onClose={() => setShareFile(undefined)} /> : null}
      <AlertDialog open={Boolean(deleteFile)} onOpenChange={(open) => { if (!open && !removal.isPending) setDeleteFile(undefined) }}>
        <AlertDialogContent>
          <AlertDialogHeader>
            <AlertDialogTitle>删除文件</AlertDialogTitle>
            <AlertDialogDescription className="break-all">删除 {deleteFile?.filename} 后，其分享链接也会失效。</AlertDialogDescription>
          </AlertDialogHeader>
          {removal.isError ? <ErrorNotice error={removal.error} /> : null}
          <AlertDialogFooter>
            <AlertDialogCancel disabled={removal.isPending}>取消</AlertDialogCancel>
            <AlertDialogAction variant="destructive" disabled={!deleteFile || removal.isPending}
              onClick={() => { if (deleteFile) removal.mutate(deleteFile.id) }}>
              {removal.isPending ? "正在删除" : "删除"}
            </AlertDialogAction>
          </AlertDialogFooter>
        </AlertDialogContent>
      </AlertDialog>
    </>
  )
}
