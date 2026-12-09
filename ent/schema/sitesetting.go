package schema

import (
	"entgo.io/ent"
	"entgo.io/ent/schema/field"
)

// SiteSetting stores the public SEO snapshot returned by GET /api/settings/seo.
type SiteSetting struct{ ent.Schema }

func (SiteSetting) Fields() []ent.Field {
	return []ent.Field{
		field.Int("id").Default(1).Immutable(),
		field.String("seo_title").
			Default("对象港"),
		field.Text("seo_description").
			Default("对象港是自托管的对象存储网关，统一管理图片、私有文件和多种存储源，支持授权下载与限时分享。"),
		field.Text("seo_keywords").
			Default("对象港,对象存储,OSS 网关,S3,图库,私有文件,文件分享"),
		field.String("seo_icp").
			Default(""),
		field.String("public_security").
			Default(""),
		field.Text("seo_icon").
			Default(""),
	}
}
