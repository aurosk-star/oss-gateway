package domain

// SEOSettings is the public site-wide SEO snapshot. Its JSON field names
// preserve the upstream GET /api/settings/seo contract.
type SEOSettings struct {
	SEOTitle       string `json:"seo_title"`
	SEODescription string `json:"seo_description"`
	SEOKeywords    string `json:"seo_keywords"`
	SEOICP         string `json:"seo_icp"`
	PublicSecurity string `json:"public_security"`
	SEOIcon        string `json:"seo_icon"`
}
