package s3

import (
	"encoding/xml"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

const xmlTimeLayout = "2006-01-02T15:04:05.000Z"

type locationConstraint struct {
	XMLName xml.Name `xml:"LocationConstraint"`
	XMLNS   string   `xml:"xmlns,attr"`
	Region  string   `xml:",chardata"`
}

type ownerDocument struct {
	ID          string
	DisplayName string
}

type bucketDocument struct {
	Name         string
	CreationDate string
}

type bucketsDocument struct {
	XMLName xml.Name `xml:"ListAllMyBucketsResult"`
	XMLNS   string   `xml:"xmlns,attr"`
	Owner   ownerDocument
	Buckets []bucketDocument `xml:"Buckets>Bucket"`
}

func (h *handler) listBuckets(w http.ResponseWriter, r *http.Request, signature *authorization, credential Credential, query url.Values) error {
	if r.Method != http.MethodGet || len(query) != 0 {
		return notImplemented
	}
	if !credential.Read {
		return accessDenied
	}
	if _, err := signature.readBody(r, 0); err != nil {
		return err
	}
	buckets, err := h.backend.ListBuckets(r.Context(), credential)
	if err != nil {
		return err
	}
	document := bucketsDocument{
		XMLNS: xmlNamespace,
		Owner: ownerDocument{ID: strconv.Itoa(credential.OwnerID)},
	}
	for _, bucket := range buckets {
		document.Buckets = append(document.Buckets, bucketDocument{Name: bucket.Name, CreationDate: bucket.CreatedAt.UTC().Format(xmlTimeLayout)})
	}
	writeXML(w, http.StatusOK, document)
	return nil
}

type objectDocument struct {
	Key          string
	LastModified string
	ETag         string
	Size         int64
	StorageClass string
	Owner        *ownerDocument `xml:",omitempty"`
}

type prefixDocument struct{ Prefix string }

type listDocument struct {
	XMLName               xml.Name `xml:"ListBucketResult"`
	XMLNS                 string   `xml:"xmlns,attr"`
	Name                  string
	Prefix                string
	Delimiter             string `xml:",omitempty"`
	StartAfter            string `xml:",omitempty"`
	EncodingType          string `xml:",omitempty"`
	MaxKeys               int
	KeyCount              *int    `xml:",omitempty"`
	Marker                *string `xml:",omitempty"`
	NextMarker            string  `xml:",omitempty"`
	ContinuationToken     string  `xml:",omitempty"`
	NextContinuationToken string  `xml:",omitempty"`
	IsTruncated           bool
	Contents              []objectDocument
	CommonPrefixes        []prefixDocument
}

func (h *handler) listObjects(w http.ResponseWriter, r *http.Request, signature *authorization, bucket Bucket, query url.Values, legacy bool) error {
	if _, err := signature.readBody(r, 0); err != nil {
		return err
	}
	if !legacy && !hasOnlyQuery(query, "list-type", "prefix", "delimiter", "start-after", "continuation-token", "max-keys", "encoding-type", "fetch-owner") {
		return notImplemented
	}
	limit, err := parseLimit(query, "max-keys", 1000)
	if err != nil {
		return err
	}
	encode, err := keyEncoder(query.Get("encoding-type"))
	if err != nil {
		return err
	}
	opts := ListOptions{
		Prefix: query.Get("prefix"), Delimiter: query.Get("delimiter"), StartAfter: query.Get("start-after"),
		ContinuationToken: query.Get("continuation-token"), MaxKeys: limit,
	}
	if legacy {
		opts.StartAfter = query.Get("marker")
	}
	if !validListValue(opts.Prefix) || !validListValue(opts.Delimiter) || !validListValue(opts.StartAfter) || len(opts.ContinuationToken) > 8192 {
		return invalidArgument
	}
	var result ListResult
	if limit > 0 {
		result, err = h.backend.ListObjects(r.Context(), bucket, opts)
		if err != nil {
			return err
		}
	}
	document := listDocument{
		XMLNS: xmlNamespace, Name: bucket.Name,
		Prefix: encode(opts.Prefix), Delimiter: encode(opts.Delimiter), StartAfter: encode(opts.StartAfter),
		EncodingType: query.Get("encoding-type"), MaxKeys: limit,
		ContinuationToken: opts.ContinuationToken, NextContinuationToken: result.NextContinuationToken,
		IsTruncated: result.NextContinuationToken != "",
	}
	if legacy {
		marker := encode(opts.StartAfter)
		document.Marker = &marker
		document.StartAfter = ""
		document.NextContinuationToken = ""
		if document.IsTruncated {
			last := ""
			for _, object := range result.Objects {
				last = max(last, object.Key)
			}
			for _, prefix := range result.CommonPrefixes {
				last = max(last, prefix)
			}
			document.NextMarker = encode(last)
		}
	} else {
		count := len(result.Objects) + len(result.CommonPrefixes)
		document.KeyCount = &count
	}
	var owner *ownerDocument
	if legacy || query.Get("fetch-owner") == "true" {
		owner = &ownerDocument{ID: strconv.Itoa(bucket.OwnerID)}
	}
	for _, object := range result.Objects {
		document.Contents = append(document.Contents, objectDocument{
			Key: encode(object.Key), LastModified: object.LastModified.UTC().Format(xmlTimeLayout),
			ETag: quoteETag(object.ETag), Size: object.Size, StorageClass: "STANDARD", Owner: owner,
		})
	}
	for _, prefix := range result.CommonPrefixes {
		document.CommonPrefixes = append(document.CommonPrefixes, prefixDocument{Prefix: encode(prefix)})
	}
	writeXML(w, http.StatusOK, document)
	return nil
}

func hasOnlyQuery(query url.Values, allowed ...string) bool {
	for key := range query {
		present := false
		for _, name := range allowed {
			if key == name {
				present = true
				break
			}
		}
		if !present {
			return false
		}
	}
	return true
}

func parseLimit(query url.Values, key string, maxValue int) (int, error) {
	if !query.Has(key) {
		return maxValue, nil
	}
	value, err := strconv.Atoi(query.Get(key))
	if err != nil || value < 0 {
		return 0, invalidArgument
	}
	return min(value, maxValue), nil
}

func validListValue(value string) bool {
	return len(value) <= 1024 && utf8.ValidString(value) && !strings.ContainsFunc(value, unicode.IsControl)
}

func keyEncoder(encoding string) (func(string) string, error) {
	switch encoding {
	case "":
		return func(value string) string { return value }, nil
	case "url":
		return func(value string) string { return strings.ReplaceAll(url.QueryEscape(value), "+", "%20") }, nil
	default:
		return nil, invalidArgument
	}
}
