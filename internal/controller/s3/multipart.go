package s3

import (
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/xml"
	"hash"
	"hash/crc64"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"
)

type MultipartBackend interface {
	CreateMultipart(ctx context.Context, bucket Bucket, key string, input PutInput) (string, error)
	UploadPart(ctx context.Context, bucket Bucket, key, uploadID string, number int, receive func(io.Writer) error) (Part, error)
	ListParts(ctx context.Context, bucket Bucket, key, uploadID string, marker, limit int) (PartList, error)
	ListMultipart(ctx context.Context, bucket Bucket, opts MultipartListOptions) (MultipartList, error)
	CompleteMultipart(ctx context.Context, bucket Bucket, key, uploadID string, parts []CompletedPart, conditions Conditions) (Object, error)
	AbortMultipart(ctx context.Context, bucket Bucket, key, uploadID string) error
}

type Part struct {
	Number       int
	ETag         string
	Size         int64
	LastModified time.Time
}

type CompletedPart struct {
	Number            int `xml:"PartNumber"`
	ETag              string
	ChecksumCRC64NVME string `xml:"ChecksumCRC64NVME,omitempty"`
}

func MultipartChecksum() hash.Hash64 { return crc64.New(crc64NVME) }

func MultipartChecksumText(digest hash.Hash64) string {
	return base64.StdEncoding.EncodeToString(binary.BigEndian.AppendUint64(nil, digest.Sum64()))
}

func ValidateMultipartChecksum(wire string, digest hash.Hash64) error {
	if wire != "" && wire != MultipartChecksumText(digest) {
		return badDigest
	}
	return nil
}

type PartList struct {
	Parts      []Part
	NextMarker int
}

type MultipartListOptions struct {
	Prefix, Delimiter, KeyMarker, UploadIDMarker string
	MaxUploads                                   int
}

type MultipartList struct {
	Uploads                           []MultipartUpload
	CommonPrefixes                    []string
	NextKeyMarker, NextUploadIDMarker string
}

type MultipartUpload struct {
	Key, UploadID string
	Initiated     time.Time
}

var (
	malformedXML                 = APIError{"MalformedXML", "The XML you provided was not well formed or did not validate.", http.StatusBadRequest}
	multipartChecksumUnsupported = APIError{"NotImplemented", "This multipart object checksum option is unsupported. Individual parts may carry request checksums.", http.StatusNotImplemented}
)

type initiateDocument struct {
	XMLName     xml.Name `xml:"InitiateMultipartUploadResult"`
	XMLNS       string   `xml:"xmlns,attr"`
	Bucket, Key string
	UploadID    string `xml:"UploadId"`
}

type completeRequest struct {
	XMLName xml.Name              `xml:"CompleteMultipartUpload"`
	Parts   []completeRequestPart `xml:"Part"`
}

type completeRequestPart struct {
	CompletedPart
	OtherFields []struct{ XMLName xml.Name } `xml:",any"`
}

type completedDocument struct {
	XMLName           xml.Name `xml:"CompleteMultipartUploadResult"`
	XMLNS             string   `xml:"xmlns,attr"`
	Bucket, Key, ETag string
}

type partDocument struct {
	PartNumber         int
	LastModified, ETag string
	Size               int64
}

type partsDocument struct {
	XMLName                                          xml.Name `xml:"ListPartsResult"`
	XMLNS                                            string   `xml:"xmlns,attr"`
	Bucket, Key                                      string
	UploadID                                         string `xml:"UploadId"`
	StorageClass                                     string
	PartNumberMarker, NextPartNumberMarker, MaxParts int
	IsTruncated                                      bool
	Parts                                            []partDocument `xml:"Part"`
}

type multipartUploadDocument struct {
	Key                     string
	UploadID                string `xml:"UploadId"`
	StorageClass, Initiated string
}

type multipartListDocument struct {
	XMLName                         xml.Name `xml:"ListMultipartUploadsResult"`
	XMLNS                           string   `xml:"xmlns,attr"`
	Bucket, KeyMarker               string
	UploadIDMarker                  string `xml:"UploadIdMarker"`
	NextKeyMarker                   string
	NextUploadIDMarker              string `xml:"NextUploadIdMarker"`
	Prefix, Delimiter, EncodingType string
	MaxUploads                      int
	IsTruncated                     bool
	Uploads                         []multipartUploadDocument `xml:"Upload"`
	CommonPrefixes                  []prefixDocument
}

func (h *handler) serveMultipart(w http.ResponseWriter, r *http.Request, signature *authorization, bucket Bucket, target requestTarget) error {
	backend, ok := h.backend.(MultipartBackend)
	if !ok {
		return notImplemented
	}
	query := target.query
	ctx := r.Context()
	switch {
	case r.Method == http.MethodGet && target.key == "" && query.Has("uploads"):
		return h.listMultipart(w, r, signature, backend, bucket, target)

	case r.Method == http.MethodPost && target.key != "" && query.Has("uploads") && len(query) == 1:
		// AWS CLI sends CRC64NVME by default even when it submits only ETags
		// on completion. An explicit checksum type opts into object validation.
		algorithm := r.Header.Get("X-Amz-Checksum-Algorithm")
		if r.Header.Get("X-Amz-Checksum-Type") != "" || algorithm != "" && algorithm != "CRC64NVME" {
			return multipartChecksumUnsupported
		}
		if _, err := signature.readBody(r, 0); err != nil {
			return err
		}
		input, err := parsePutInput(r)
		if err != nil {
			return err
		}
		id, err := backend.CreateMultipart(ctx, bucket, target.key, input)
		if err != nil {
			return err
		}
		writeXML(w, http.StatusOK, initiateDocument{XMLNS: xmlNamespace, Bucket: bucket.Name, Key: target.key, UploadID: id})
		return nil
	}

	id := query.Get("uploadId")
	if id == "" || len(id) > 256 || target.key == "" {
		return invalidArgument
	}
	switch r.Method {
	case http.MethodPut:
		if !hasOnlyQuery(query, "uploadId", "partNumber") || r.Header.Get("X-Amz-Copy-Source") != "" {
			return notImplemented
		}
		partNumber, err := strconv.Atoi(query.Get("partNumber"))
		if err != nil || partNumber < 1 || partNumber > 10000 {
			return invalidArgument
		}
		digest := MultipartChecksum()
		part, err := backend.UploadPart(ctx, bucket, target.key, id, partNumber, func(dst io.Writer) error {
			return signature.writeBody(r, h.maxObjectSize, io.MultiWriter(dst, digest))
		})
		if err != nil {
			return err
		}
		w.Header().Set("ETag", quoteETag(part.ETag))
		w.Header().Set("X-Amz-Checksum-Crc64nvme", MultipartChecksumText(digest))
		w.WriteHeader(http.StatusOK)
		return nil

	case http.MethodGet:
		return h.listParts(w, r, signature, backend, bucket, target, id)

	case http.MethodPost:
		if len(query) != 1 {
			return notImplemented
		}
		// These checksum headers describe the assembled object. The payload
		// reader separately verifies the XML body transport digest.
		for name := range r.Header {
			if strings.HasPrefix(strings.ToLower(name), "x-amz-checksum-") {
				return multipartChecksumUnsupported
			}
		}
		data, err := signature.readBody(r, xmlRequestLimit)
		if err != nil {
			return err
		}
		var input completeRequest
		if err := xml.Unmarshal(data, &input); err != nil || len(input.Parts) == 0 || len(input.Parts) > 10000 {
			return malformedXML
		}
		parts := make([]CompletedPart, 0, len(input.Parts))
		last := 0
		for _, part := range input.Parts {
			for _, field := range part.OtherFields {
				if strings.HasPrefix(field.XMLName.Local, "Checksum") {
					return multipartChecksumUnsupported
				}
			}
			if part.ChecksumCRC64NVME != "" {
				decoded, err := base64.StdEncoding.DecodeString(part.ChecksumCRC64NVME)
				if err != nil || len(decoded) != 8 {
					return badDigest
				}
			}
			if part.Number <= last || part.Number > 10000 {
				return APIError{"InvalidPartOrder", "The list of parts was not in ascending order.", http.StatusBadRequest}
			}
			if part.ETag == "" || len(part.ETag) > 128 {
				return APIError{"InvalidPart", "One or more of the specified parts could not be found.", http.StatusBadRequest}
			}
			last = part.Number
			parts = append(parts, part.CompletedPart)
		}
		object, err := backend.CompleteMultipart(ctx, bucket, target.key, id, parts, parseConditions(r))
		if err != nil {
			return err
		}
		writeXML(w, http.StatusOK, completedDocument{XMLNS: xmlNamespace, Bucket: bucket.Name, Key: target.key, ETag: quoteETag(object.ETag)})
		return nil

	case http.MethodDelete:
		if len(query) != 1 {
			return notImplemented
		}
		if _, err := signature.readBody(r, 0); err != nil {
			return err
		}
		if err := backend.AbortMultipart(ctx, bucket, target.key, id); err != nil {
			return err
		}
		w.WriteHeader(http.StatusNoContent)
		return nil

	default:
		return methodNotAllowed
	}
}

func (h *handler) listParts(w http.ResponseWriter, r *http.Request, signature *authorization, backend MultipartBackend, bucket Bucket, target requestTarget, id string) error {
	if !hasOnlyQuery(target.query, "uploadId", "part-number-marker", "max-parts") {
		return notImplemented
	}
	if _, err := signature.readBody(r, 0); err != nil {
		return err
	}
	limit, err := parseLimit(target.query, "max-parts", 1000)
	if err != nil {
		return err
	}
	marker := 0
	if target.query.Has("part-number-marker") {
		marker, err = strconv.Atoi(target.query.Get("part-number-marker"))
		if err != nil || marker < 0 || marker > 10000 {
			return invalidArgument
		}
	}
	result, err := backend.ListParts(r.Context(), bucket, target.key, id, marker, limit)
	if err != nil {
		return err
	}
	document := partsDocument{
		XMLNS: xmlNamespace, Bucket: bucket.Name, Key: target.key, UploadID: id, StorageClass: "STANDARD",
		PartNumberMarker: marker, MaxParts: limit, NextPartNumberMarker: result.NextMarker, IsTruncated: result.NextMarker > 0,
	}
	for _, part := range result.Parts {
		document.Parts = append(document.Parts, partDocument{
			PartNumber: part.Number, ETag: quoteETag(part.ETag), Size: part.Size,
			LastModified: part.LastModified.UTC().Format(xmlTimeLayout),
		})
	}
	writeXML(w, http.StatusOK, document)
	return nil
}

func (h *handler) listMultipart(w http.ResponseWriter, r *http.Request, signature *authorization, backend MultipartBackend, bucket Bucket, target requestTarget) error {
	query := target.query
	if !hasOnlyQuery(query, "uploads", "prefix", "delimiter", "key-marker", "upload-id-marker", "encoding-type", "max-uploads") {
		return notImplemented
	}
	if _, err := signature.readBody(r, 0); err != nil {
		return err
	}
	limit, err := parseLimit(query, "max-uploads", 1000)
	if err != nil {
		return err
	}
	encode, err := keyEncoder(query.Get("encoding-type"))
	if err != nil {
		return err
	}
	opts := MultipartListOptions{
		Prefix: query.Get("prefix"), Delimiter: query.Get("delimiter"), KeyMarker: query.Get("key-marker"),
		UploadIDMarker: query.Get("upload-id-marker"), MaxUploads: limit,
	}
	if !validListValue(opts.Prefix) || !validListValue(opts.Delimiter) || !validListValue(opts.KeyMarker) || len(opts.UploadIDMarker) > 256 {
		return invalidArgument
	}
	var result MultipartList
	if limit > 0 {
		result, err = backend.ListMultipart(r.Context(), bucket, opts)
		if err != nil {
			return err
		}
	}
	document := multipartListDocument{
		XMLNS: xmlNamespace, Bucket: bucket.Name, KeyMarker: encode(opts.KeyMarker), UploadIDMarker: opts.UploadIDMarker,
		NextKeyMarker: encode(result.NextKeyMarker), NextUploadIDMarker: result.NextUploadIDMarker,
		Prefix: encode(opts.Prefix), Delimiter: encode(opts.Delimiter), EncodingType: query.Get("encoding-type"),
		MaxUploads: limit, IsTruncated: result.NextKeyMarker != "",
	}
	for _, upload := range result.Uploads {
		document.Uploads = append(document.Uploads, multipartUploadDocument{
			Key: encode(upload.Key), UploadID: upload.UploadID, StorageClass: "STANDARD", Initiated: upload.Initiated.UTC().Format(xmlTimeLayout),
		})
	}
	for _, prefix := range result.CommonPrefixes {
		document.CommonPrefixes = append(document.CommonPrefixes, prefixDocument{Prefix: encode(prefix)})
	}
	writeXML(w, http.StatusOK, document)
	return nil
}
