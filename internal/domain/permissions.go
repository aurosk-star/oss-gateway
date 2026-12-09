package domain

import (
	"slices"
	"strings"
)

const (
	PermissionUserCreate      = "user:create"
	PermissionUserDelete      = "user:delete"
	PermissionUserRoleUpdate  = "user:role:update"
	PermissionUserUpdate      = "user:permission:update"
	PermissionUserReset       = "user:password:reset"
	PermissionSettingList     = "setting:list"
	PermissionSettingUpload   = "setting:upload"
	PermissionSettingImage    = "setting:image"
	PermissionSettingSecurity = "setting:security"
	PermissionSettingNotify   = "setting:notification"
	PermissionSettingAPI      = "setting:api"
	PermissionSettingSEO      = "setting:seo"
	PermissionFileUpload      = "file:upload"
)

var permissionNames = map[string]string{
	PermissionUserCreate:      "添加用户",
	PermissionUserDelete:      "删除用户",
	PermissionUserRoleUpdate:  "修改角色",
	PermissionUserUpdate:      "编辑权限",
	PermissionUserReset:       "重置密码",
	PermissionSettingList:     "查看设置",
	PermissionSettingUpload:   "上传与存储",
	PermissionSettingImage:    "图片处理",
	PermissionSettingSecurity: "安全与登录",
	PermissionSettingNotify:   "通知",
	PermissionSettingAPI:      "API",
	PermissionSettingSEO:      "站点SEO",
	PermissionFileUpload:      "上传文件",
	"tag:create":              "新增Tag",
	"tag:delete":              "删除Tag",
	"tag:update":              "编辑Tag",
	"storage:create":          "新增存储",
	"storage:update":          "编辑存储",
	"storage:delete":          "删除存储",
	"image:delete":            "删除图片",
	"image:tag:add":           "添加图片标签",
	"image:tag:delete":        "删除图片标签",
	"image:access:source":     "图片存储源",
}

// PermissionName returns the display name and whether the code can be assigned.
func PermissionName(code string) (string, bool) {
	name, known := permissionNames[code]
	return name, known
}

// CanManage identifies a signed-in account eligible for management permissions.
func (p Principal) CanManage() bool {
	return p.UserID > 0 && p.Role != RoleGuest && !p.APIToken
}

func (p Principal) IsSuperAdmin() bool {
	return p.CanManage() && p.UserID == SuperAdminID
}

func (p Principal) HasPermissionCode(code string) bool {
	return slices.Contains(p.PermissionCodes, code)
}

func (p Principal) CanManagePermission(code string) bool {
	return p.CanManage() && (p.IsSuperAdmin() || p.HasPermissionCode("*") || p.HasPermissionCode(code))
}

func (p Principal) CanManageSettings() bool {
	if !p.CanManage() {
		return false
	}
	if p.IsSuperAdmin() || p.HasPermissionCode("*") {
		return true
	}
	for _, code := range p.PermissionCodes {
		if strings.HasPrefix(code, "setting:") {
			return true
		}
	}
	return false
}
