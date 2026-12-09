import { Alert, AlertDescription } from "@/components/ui/alert"

export function ManagementSuccess({ children }: { children: string }) {
  return (
    <Alert role="status">
      <AlertDescription>{children}</AlertDescription>
    </Alert>
  )
}

export const managementRoles: Record<number, string> = { 1: "管理员", 2: "游客", 3: "普通用户" }
