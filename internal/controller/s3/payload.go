package s3

import (
	"bufio"
	"bytes"
	"crypto/md5"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"hash"
	"hash/crc32"
	"hash/crc64"
	"io"
	"net/http"
	"slices"
	"strconv"
	"strings"
)

var (
	incompleteBody  = APIError{"IncompleteBody", "The request body did not contain the declared number of bytes.", http.StatusBadRequest}
	badDigest       = APIError{"BadDigest", "The calculated checksum does not match the checksum you provided.", http.StatusBadRequest}
	payloadMismatch = APIError{"XAmzContentSHA256Mismatch", "The provided X-Amz-Content-SHA256 does not match the request body.", http.StatusBadRequest}
	crc64NVME       = crc64.MakeTable(0x9a6c9329ac4bc9b5)
	crc32C          = crc32.MakeTable(crc32.Castagnoli)
)

func (a *authorization) readBody(r *http.Request, limit int64) ([]byte, error) {
	if strings.HasPrefix(a.payloadHash, "STREAMING-") {
		return a.readChunkedBody(r, limit)
	}
	if r.Header.Get("X-Amz-Trailer") != "" || strings.Contains(r.Header.Get("Content-Encoding"), "aws-chunked") {
		return nil, invalidRequest
	}
	if r.ContentLength > limit {
		return nil, entityTooLarge
	}
	var body []byte
	if r.ContentLength >= 0 {
		body = make([]byte, r.ContentLength)
		if _, err := io.ReadFull(r.Body, body); err != nil {
			return nil, incompleteBody
		}
		var extra [1]byte
		if _, err := io.ReadFull(r.Body, extra[:]); err != io.EOF {
			return nil, incompleteBody
		}
	} else {
		var err error
		body, err = io.ReadAll(io.LimitReader(r.Body, limit+1))
		if err != nil {
			return nil, incompleteBody
		}
		if int64(len(body)) > limit {
			return nil, entityTooLarge
		}
	}
	if a.payloadHash != "UNSIGNED-PAYLOAD" && a.payloadHash != hashString(body) {
		return nil, payloadMismatch
	}
	if err := checkHeaderChecksums(r.Header, body); err != nil {
		return nil, err
	}
	return body, nil
}

func (a *authorization) readChunkedBody(r *http.Request, limit int64) ([]byte, error) {
	var body bytes.Buffer
	if err := a.writeChunkedBody(r, limit, &body); err != nil {
		return nil, err
	}
	return body.Bytes(), nil
}

func (a *authorization) writeBody(r *http.Request, limit int64, dst io.Writer) error {
	if strings.HasPrefix(a.payloadHash, "STREAMING-") {
		return a.writeChunkedBody(r, limit, dst)
	}
	if r.Header.Get("X-Amz-Trailer") != "" || strings.Contains(r.Header.Get("Content-Encoding"), "aws-chunked") {
		return invalidRequest
	}
	if r.ContentLength > limit {
		return entityTooLarge
	}
	checks, err := newPayloadChecks(r.Header, "")
	if err != nil {
		return err
	}
	sink := &payloadOutput{writer: io.MultiWriter(dst, checks)}
	var output io.Writer = sink
	payload := sha256.New()
	if a.payloadHash != "UNSIGNED-PAYLOAD" {
		output = io.MultiWriter(sink, payload)
	}
	if r.ContentLength >= 0 {
		if _, err := io.CopyN(output, r.Body, r.ContentLength); err != nil {
			if sink.err != nil {
				return sink.err
			}
			return incompleteBody
		}
		var extra [1]byte
		if _, err := io.ReadFull(r.Body, extra[:]); err != io.EOF {
			return incompleteBody
		}
	} else {
		_, err := io.CopyN(output, r.Body, limit)
		if err != nil {
			if sink.err != nil {
				return sink.err
			}
			if err != io.EOF {
				return incompleteBody
			}
		} else {
			var extra [1]byte
			switch _, err := io.ReadFull(r.Body, extra[:]); err {
			case nil:
				return entityTooLarge
			case io.EOF:
			default:
				return incompleteBody
			}
		}
	}
	if a.payloadHash != "UNSIGNED-PAYLOAD" && a.payloadHash != hex.EncodeToString(payload.Sum(nil)) {
		return payloadMismatch
	}
	return checks.verifyHeaders()
}

type payloadOutput struct {
	writer io.Writer
	err    error
}

func (w *payloadOutput) Write(p []byte) (int, error) {
	n, err := w.writer.Write(p)
	w.err = err
	return n, err
}

func (a *authorization) writeChunkedBody(r *http.Request, limit int64, dst io.Writer) error {
	hasChunkEncoding := slices.Contains(strings.Split(strings.ReplaceAll(r.Header.Get("Content-Encoding"), " ", ""), ","), "aws-chunked")
	if !hasChunkEncoding || !slices.Contains(a.signedHeaders, "content-encoding") || !slices.Contains(a.signedHeaders, "x-amz-decoded-content-length") {
		return invalidRequest
	}
	declared, err := strconv.ParseInt(r.Header.Get("X-Amz-Decoded-Content-Length"), 10, 64)
	if err != nil || declared < 0 || len(r.Header.Values("X-Amz-Decoded-Content-Length")) != 1 {
		return invalidRequest
	}
	if declared > limit {
		return entityTooLarge
	}
	trailer := strings.ToLower(strings.TrimSpace(r.Header.Get("X-Amz-Trailer")))
	trailerRequired := strings.HasSuffix(a.payloadHash, "-TRAILER")
	if trailerRequired && (trailer == "" || !slices.Contains(a.signedHeaders, "x-amz-trailer")) || !trailerRequired && trailer != "" {
		return invalidRequest
	}
	if trailerRequired && !strings.HasPrefix(trailer, "x-amz-checksum-") {
		return invalidRequest
	}

	// The wire format has bounded overhead per chunk and a short trailer section.
	// Reserve only the signed, decoded byte count.
	checks, err := newPayloadChecks(r.Header, trailer)
	if err != nil {
		return err
	}
	output := &payloadOutput{writer: io.MultiWriter(dst, checks)}
	wireLimit := &io.LimitedReader{R: r.Body, N: declared + (2 << 20) + 1}
	wire := bufio.NewReaderSize(wireLimit, 4096)
	remaining := declared
	chunkHash := sha256.New()
	signed := strings.HasPrefix(a.payloadHash, "STREAMING-AWS4")
	previous := a.wireSignature
	for {
		line, err := readWireLine(wire)
		if err != nil {
			return incompleteBody
		}
		sizeHex, extensions, _ := strings.Cut(line, ";")
		size, err := strconv.ParseUint(sizeHex, 16, 64)
		if err != nil || size > uint64(remaining) {
			return incompleteBody
		}
		if signed && !strings.HasPrefix(extensions, "chunk-signature=") || !signed && extensions != "" {
			return invalidRequest
		}
		chunkHash.Reset()
		if size != 0 {
			var chunkOutput io.Writer = output
			if signed {
				chunkOutput = io.MultiWriter(output, chunkHash)
			}
			if _, err := io.CopyN(chunkOutput, wire, int64(size)); err != nil {
				if output.err != nil {
					return output.err
				}
				return incompleteBody
			}
			remaining -= int64(size)
			if separator, err := readWireLine(wire); err != nil || separator != "" {
				return incompleteBody
			}
		}
		if signed {
			signature := strings.TrimPrefix(extensions, "chunk-signature=")
			message := strings.Join([]string{
				signingAlgorithm + "-PAYLOAD", a.at.Format(signingTimeLayout), a.scope,
				previous, emptyPayloadHash, hex.EncodeToString(chunkHash.Sum(nil)),
			}, "\n")
			if !validHexHash(signature) || !a.matches(message, signature) {
				return signatureMismatch
			}
			previous = signature
		}
		if size == 0 {
			break
		}
	}
	if remaining != 0 {
		return incompleteBody
	}
	if trailerRequired {
		line, err := readWireLine(wire)
		name, value, ok := strings.Cut(line, ":")
		value = strings.TrimSpace(value)
		if err != nil || !ok || name != trailer || value == "" {
			return invalidRequest
		}
		if err := checks.verify(name, value); err != nil {
			return err
		}
		if signed {
			line, err := readWireLine(wire)
			signature, ok := strings.CutPrefix(line, "x-amz-trailer-signature:")
			message := strings.Join([]string{
				signingAlgorithm + "-TRAILER", a.at.Format(signingTimeLayout), a.scope, previous,
				hashString([]byte(name + ":" + value + "\n")),
			}, "\n")
			if err != nil || !ok || !validHexHash(signature) || !a.matches(message, signature) {
				return signatureMismatch
			}
		}
	}
	if end, err := readWireLine(wire); err != nil || end != "" {
		return incompleteBody
	}
	if _, err := wire.ReadByte(); err != io.EOF || wireLimit.N == 0 {
		return incompleteBody
	}
	return checks.verifyHeaders()
}

func readWireLine(wire *bufio.Reader) (string, error) {
	line, err := wire.ReadSlice('\n')
	if err != nil || len(line) < 2 || line[len(line)-2] != '\r' {
		return "", incompleteBody
	}
	return string(line[:len(line)-2]), nil
}

func checkHeaderChecksums(headers http.Header, data []byte) error {
	checks, err := newPayloadChecks(headers, "")
	if err != nil {
		return err
	}
	_, _ = checks.Write(data)
	return checks.verifyHeaders()
}

type payloadChecks struct {
	digests map[string]hash.Hash
	headers map[string]string
}

func newPayloadChecks(headers http.Header, trailer string) (*payloadChecks, error) {
	checks := &payloadChecks{digests: make(map[string]hash.Hash), headers: make(map[string]string)}
	for name, values := range headers {
		name = strings.ToLower(name)
		if name == "x-amz-checksum-mode" || name == "x-amz-checksum-type" || name == "x-amz-checksum-algorithm" {
			continue
		}
		if name != "content-md5" && !strings.HasPrefix(name, "x-amz-checksum-") {
			continue
		}
		if len(values) != 1 {
			return nil, invalidRequest
		}
		checks.headers[name] = values[0]
	}
	for name := range checks.headers {
		if err := checks.add(name); err != nil {
			return nil, err
		}
	}
	if trailer != "" && checks.digests[trailer] == nil {
		if err := checks.add(trailer); err != nil {
			return nil, err
		}
	}
	return checks, nil
}

func (c *payloadChecks) add(name string) error {
	var digest hash.Hash
	switch name {
	case "content-md5":
		digest = md5.New()
	case "x-amz-checksum-crc32":
		digest = crc32.NewIEEE()
	case "x-amz-checksum-crc32c":
		digest = crc32.New(crc32C)
	case "x-amz-checksum-crc64nvme":
		digest = crc64.New(crc64NVME)
	case "x-amz-checksum-sha1":
		digest = sha1.New()
	case "x-amz-checksum-sha256":
		digest = sha256.New()
	default:
		return invalidRequest
	}
	c.digests[name] = digest
	return nil
}

func (c *payloadChecks) Write(data []byte) (int, error) {
	for _, digest := range c.digests {
		_, _ = digest.Write(data)
	}
	return len(data), nil
}

func (c *payloadChecks) verifyHeaders() error {
	for name, value := range c.headers {
		if err := c.verify(name, value); err != nil {
			return err
		}
	}
	return nil
}

func (c *payloadChecks) verify(name, wire string) error {
	expected, err := base64.StdEncoding.DecodeString(wire)
	if err != nil || !bytes.Equal(expected, c.digests[name].Sum(nil)) {
		return badDigest
	}
	return nil
}
