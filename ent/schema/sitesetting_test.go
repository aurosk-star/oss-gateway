package schema

import "testing"

func TestSiteSettingSchemaContract(t *testing.T) {
	fields := SiteSetting{}.Fields()
	want := []struct {
		name         string
		hasDef       bool
		defaultValue any
	}{
		{"id", true, 1},
		{"seo_title", true, "对象港"},
		{"seo_description", true, "对象港是自托管的对象存储网关，统一管理图片、私有文件和多种存储源，支持授权下载与限时分享。"},
		{"seo_keywords", true, "对象港,对象存储,OSS 网关,S3,图库,私有文件,文件分享"},
		{"seo_icp", true, ""},
		{"public_security", true, ""},
		{"seo_icon", true, ""},
	}
	if len(fields) != len(want) {
		t.Fatalf("field count = %d, want %d", len(fields), len(want))
	}
	for index, expected := range want {
		descriptor := fields[index].Descriptor()
		if descriptor.Name != expected.name {
			t.Fatalf("field[%d] = %q, want %q", index, descriptor.Name, expected.name)
		}
		if (descriptor.Default != nil) != expected.hasDef {
			t.Fatalf("field %q default presence = %v, want %v", expected.name, descriptor.Default != nil, expected.hasDef)
		}
		if descriptor.Default != expected.defaultValue {
			t.Fatalf("field %q default = %#v, want %#v", expected.name, descriptor.Default, expected.defaultValue)
		}
		if descriptor.Optional {
			t.Fatalf("field %q must be required with an empty default", expected.name)
		}
	}
}
