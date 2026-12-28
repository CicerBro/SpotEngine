package media

import (
	"bytes"
	"compress/flate"
	"compress/gzip"
	"compress/zlib"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"hash/crc32"
	"io"
	"strings"
	"testing"

	"golang.org/x/text/encoding/unicode"
)

const pngFixture = "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mNk+A8AAQUBAScY42YAAAAASUVORK5CYII="

const webpFixture = "UklGRhoAAABXRUJQVlA4TA4AAAAvAAAAAAcQEf0PRET/Aw=="

const webpAnimationFixture = "UklGRoAAAABXRUJQVlA4WAoAAAACAAAAAAAAAAAAQU5JTQYAAAD/////AABBTk1GJgAAAAAAAAAAAAAAAAAAAGQAAABWUDhMDgAAAC8AAAAABxAR/Q9ERP8DQU5NRiYAAAAAAAAAAAAAAAAAAABkAAAAVlA4TA4AAAAvAAAAAAcQEf0PRET/Aw=="

const avifFixture = "AAAAHGZ0eXBhdmlmAAAAAGF2aWZtaWYxbWlhZgAAAOltZXRhAAAAAAAAACFoZGxyAAAAAAAAAABwaWN0AAAAAAAAAAAAAAAAAAAAAA5waXRtAAAAAAABAAAAHmlsb2MAAAAARAAAAQABAAAAAQAAAQ0AAAAVAAAAKGlpbmYAAAAAAAEAAAAaaW5mZQIAAAAAAQAAYXYwMUNvbG9yAAAAAGhpcHJwAAAASWlwY28AAAAUaXNwZQAAAAAAAAABAAAAAQAAAA5waXhpAAAAAAEIAAAADGF2MUOBABwAAAAAE2NvbHJuY2x4AAEADQAGgAAAABdpcG1hAAAAAAAAAAEAAQQBAoMEAAAAHW1kYXQSAAoHGAAGGAhoNTIIEABGapKLQIo="

const bzFixture = "QlpoOTFBWSZTWeoZds0AAAOZgFAAgAcbNQ4QIAAxTTIxMTEIg0zSB6mgLKz0VwkpMEvHQb5HZ8bSnxdyRThQkOoZds0="

const bzLargeFixture = "QlpoOTFBWSZTWbMPuygAAAHZgIAEAACABTABABAACCAAMQZMQFUmIyXU31caFSEazNWHxdyRThQkLMPuygA="

func TestSpotnetMultipartPNG(t *testing.T) {
	articles := [][]byte{
		fixture(t, "iVBORz1CPUMaPUMNCj1BPUE9QT1CSUhEDQpSPUE9QT1BAT1BPQ0KQT1BAQgEPUE9QT0NCkG1HAwCPUE="),
		fixture(t, "PUE9QQtJREFUeNoNCmNk+A89QQEFAQEnDQoY42Y9QT1BPUE9QQ0KSUVORK5CYII="),
	}
	image, err := DecodeImage(articles)
	if err != nil {
		t.Fatal(err)
	}
	if image.ContentType != "image/png" || !bytes.Equal(image.Data, fixture(t, pngFixture)) {
		t.Fatal("multipart image did not reproduce the original PNG")
	}

	articles = [][]byte{[]byte("x="), []byte("\r\nA=B\n=C=Dz")}
	data, err := unescapeSpotnet(articles, 6, true)
	if err != nil || string(data) != "x\x00\r\n=z" {
		t.Fatalf("escapes across transport boundaries = %q, %v", data, err)
	}
}

func TestSegmentEncodingsAndLimits(t *testing.T) {
	want := []byte{0, '\n', '\r', '=', '.', 255}
	yenc := yencArticle(want, 0)
	cases := map[string][]byte{
		"yenc":        yenc,
		"mime base64": []byte("Content-Type: application/octet-stream\r\nContent-Transfer-Encoding: BASE64\r\n\r\nAAoNPS7/"),
		"base64":      []byte("begin-base64 644 media.bin\r\nAAoNPS7/\r\n===="),
		"uuencoded":   []byte("begin 644 media.bin\r\n&``H-/2[_\r\n`\r\nend"),
		"spotnet":     spotnetArticle(want),
	}
	for name, article := range cases {
		t.Run(name, func(t *testing.T) {
			data, _, err := decodeSegments([][]byte{article}, segmentLimits{1, len(article), 20, len(want)}, false)
			if err != nil || !bytes.Equal(data, want) {
				t.Fatalf("decoded = %x, %v, want %x", data, err, want)
			}
			_, _, err = decodeSegments([][]byte{article}, segmentLimits{1, len(article), 20, len(want) - 1}, false)
			if !errors.Is(err, ErrLimit) {
				t.Fatalf("oversized decoded data: %v", err)
			}
		})
	}

	for name, limits := range map[string]segmentLimits{
		"count": {1, 100, 100, 100},
		"bytes": {2, 4, 100, 100},
		"lines": {2, 100, 2, 100},
	} {
		t.Run(name, func(t *testing.T) {
			_, _, err := decodeSegments([][]byte{[]byte("x\r\ny"), []byte("z")}, limits, false)
			if !errors.Is(err, ErrLimit) {
				t.Fatalf("aggregation limit: %v", err)
			}
		})
	}
}

func TestYEncMultipartIntegrity(t *testing.T) {
	first := yencArticle([]byte("first-"), 1)
	second := yencArticle([]byte("second"), 2)
	limits := segmentLimits{4, 1_000, 20, 64}
	data, _, err := decodeSegments([][]byte{second, first}, limits, false)
	if err != nil || string(data) != "first-second" {
		t.Fatalf("multipart yEnc = %q, %v", data, err)
	}

	cases := map[string][][]byte{
		"duplicate": {first, first},
		"missing":   {second},
		"checksum":  {bytes.Replace(first, []byte(fmt.Sprintf("%08x", crc32.ChecksumIEEE([]byte("first-")))), []byte("00000000"), 1)},
		"escape":    {bytes.Replace(first, []byte("\r\n=yend"), []byte("=\r\n=yend"), 1)},
		"truncated": {first[:bytes.Index(first, []byte("=yend"))]},
	}
	for name, articles := range cases {
		t.Run(name, func(t *testing.T) {
			if _, _, err := decodeSegments(articles, limits, false); !errors.Is(err, ErrInvalid) {
				t.Fatalf("malformed yEnc accepted: %v", err)
			}
		})
	}
}

func TestWebPAndAVIFValidation(t *testing.T) {
	for name, encoded := range map[string]string{"webp": webpFixture, "avif": avifFixture} {
		t.Run(name, func(t *testing.T) {
			data := fixture(t, encoded)
			contentType, err := validateImage(data, len(data), 1)
			if contentType != "image/"+name || err != nil {
				t.Fatalf("image content type %q, %v", contentType, err)
			}

			if _, err := validateImage(data, len(data)-1, 1); !errors.Is(err, ErrLimit) {
				t.Fatalf("byte limit: %v", err)
			}
			if _, err := ValidateImage(data[:len(data)-1]); !errors.Is(err, ErrInvalid) {
				t.Fatalf("truncated container: %v", err)
			}

			var oversized = bytes.Clone(data)
			switch name {
			case "webp":
				binary.LittleEndian.PutUint32(oversized[21:25], 0x0fffffff)
			case "avif":
				index := bytes.Index(oversized, []byte("ispe"))
				binary.BigEndian.PutUint32(oversized[index+8:index+12], 65_536)
				binary.BigEndian.PutUint32(oversized[index+12:index+16], 65_536)
			}
			if _, err := ValidateImage(oversized); !errors.Is(err, ErrLimit) {
				t.Fatalf("dimension limit: %v", err)
			}
		})
	}
}

func TestAnimatedWebPValidatesEachFrame(t *testing.T) {
	data := fixture(t, webpAnimationFixture)
	if contentType, err := validateImage(data, len(data), 2); err != nil || contentType != "image/webp" {
		t.Fatalf("animated WebP: %q, %v", contentType, err)
	}
	if _, err := validateImage(data, len(data), 1); !errors.Is(err, ErrLimit) {
		t.Fatalf("animation pixel limit: %v", err)
	}
	lastFrame := bytes.LastIndex(data, []byte("VP8L"))
	data[lastFrame+8] = 0xff
	if _, err := ValidateImage(data); !errors.Is(err, ErrInvalid) {
		t.Fatalf("malformed second frame: %v", err)
	}
}

func TestAssembleNZB(t *testing.T) {
	xml := `<nzb><file subject="test"/></nzb>`
	payload := []byte(xml)
	deflate := compressed(t, "deflate", payload)
	cases := map[string][][]byte{
		"XML":      {payload},
		"deflate":  {spotnetArticle(deflate)},
		"zlib":     {spotnetArticle(compressed(t, "zlib", payload))},
		"gzip":     {spotnetArticle(compressed(t, "gzip", payload))},
		"bzip2":    {spotnetArticle(fixture(t, bzFixture))},
		"offset":   {spotnetArticle(append([]byte("custom"), deflate...))},
		"base64":   {spotnetArticle([]byte(base64.StdEncoding.EncodeToString(deflate)))},
		"yenc":     {yencArticle(payload[:15], 0), yencArticle(payload[15:], 0)},
		"wrapped":  {yencArticle(spotnetArticle(deflate), 0)},
		"trailing": {bytes.Replace(yencArticle(payload, 0), []byte("\r\n=yend"), []byte("=\r\n=yend"), 1)},
	}
	for name, bodies := range cases {
		t.Run(name, func(t *testing.T) {
			got, err := AssembleNZB(bodies)
			if err != nil || string(got) != xml {
				t.Fatalf("assembled %q, %v, want %q", got, err, xml)
			}
		})
	}

	plain := "<nzb>\n<file subject=\"=A\"/>\n</nzb>"
	got, err := AssembleNZB([][]byte{[]byte(plain)})
	if err != nil || string(got) != plain {
		t.Fatalf("literal plain NZB changed: %q, %v", got, err)
	}
	latin1 := []byte("<?xml version=\"1.0\" encoding=\"ISO-8859-1\"?><nzb><file subject=\"caf\xe9\"/></nzb>")
	got, err = AssembleNZB([][]byte{latin1})
	if err != nil || !bytes.Equal(got, latin1) {
		t.Fatalf("Latin-1 NZB changed: %q, %v", got, err)
	}
	utf16, err := unicode.UTF16(unicode.LittleEndian, unicode.UseBOM).NewEncoder().String(
		`<?xml version="1.0" encoding="UTF-16"?><nzb><file subject="café"/></nzb>`,
	)
	if err != nil {
		t.Fatal(err)
	}
	got, err = AssembleNZB([][]byte{[]byte(utf16)})
	if err != nil || string(got) != utf16 {
		t.Fatalf("UTF-16 NZB changed: %q, %v", got, err)
	}
}

func TestNZBSizeLimits(t *testing.T) {
	xml := []byte("<nzb>" + strings.Repeat("a", 4096) + "</nzb>")
	deflate := compressed(t, "deflate", xml)
	cases := map[string][]byte{
		"deflate": deflate,
		"zlib":    compressed(t, "zlib", xml),
		"gzip":    compressed(t, "gzip", xml),
		"bzip2":   fixture(t, bzLargeFixture),
		"offset":  append([]byte("custom"), deflate...),
		"base64":  []byte(base64.StdEncoding.EncodeToString(deflate)),
	}
	for name, data := range cases {
		t.Run(name, func(t *testing.T) {
			article := spotnetArticle(data)
			_, err := assembleNZB([][]byte{article}, segmentLimits{1, len(article), 100, 128}, 128)
			if !errors.Is(err, ErrLimit) {
				t.Fatalf("expanded size limit: %v", err)
			}
		})
	}

	article := spotnetArticle(deflate)
	if _, err := assembleNZB([][]byte{article}, segmentLimits{1, len(article), 100, 10_000}, 2); !errors.Is(err, ErrLimit) {
		t.Fatalf("compressed size limit: %v", err)
	}
	minimal := []byte("<nzb/>")
	for maximum := len(minimal) - 1; maximum <= len(minimal); maximum++ {
		_, err := assembleNZB([][]byte{minimal}, segmentLimits{1, len(minimal), 1, maximum}, maximum)
		if (maximum == len(minimal) && err != nil) || (maximum < len(minimal) && !errors.Is(err, ErrLimit)) {
			t.Fatalf("maximum %d: %v", maximum, err)
		}
	}
}

func TestAssembleNZBDoctypeVersions(t *testing.T) {
	const document = `<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE nzb PUBLIC "-//newzBin//DTD NZB %[1]s//EN" "http://www.newzbin.com/DTD/nzb/nzb-%[1]s.dtd">
<nzb xmlns="http://www.newzbin.com/DTD/2003/nzb"><file /></nzb>`
	for _, version := range []string{"0.9", "1.0", "1.1", "1.2", "12.34.5"} {
		t.Run(version, func(t *testing.T) {
			xml := []byte(fmt.Sprintf(document, version))
			body := spotnetArticle(compressed(t, "deflate", xml))
			got, err := AssembleNZB([][]byte{body})
			if err != nil || !bytes.Equal(got, xml) {
				t.Fatalf("NZB %s did not round-trip: %v", version, err)
			}
		})
	}
}

func TestValidateNZBDocument(t *testing.T) {
	valid := `<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE nzb PUBLIC "-//newzBin//DTD NZB 1.0//EN" "http://www.newzbin.com/DTD/nzb/nzb-1.0.dtd">
<nzb xmlns="http://www.newzbin.com/DTD/2003/nzb"><file /></nzb>`
	for _, data := range []string{
		valid,
		`<nzb/>`,
		`<!DOCTYPE nzb><nzb/>`,
		`<!DOCTYPE nzb SYSTEM 'https://newzbin.com/DTD/nzb/nzb-2.0.dtd'><nzb/>`,
		`<!DOCTYPE nzb PUBLIC '-//Newzbin//DTD NZB//EN' "https://www.newzbin.com/DTD/nzb/nzb.dtd"><nzb/>`,
		`<!DOCTYPE nzb PUBLIC "NZB 2.0 beta" 'https://www.newzbin.com/DTD/nzb/nzb-2.0-beta.dtd'><nzb/>`,
		`<nzb xmlns="https://newzbin.com/DTD/2026/nzb/"/>`,
		strings.Replace(valid, "nzb-1.0.dtd", "nzb-1.1.dtd", 1),
	} {
		if err := ValidateNZBReader(strings.NewReader(data)); err != nil {
			t.Errorf("rejected NZB %q: %v", data, err)
		}
	}
	for _, data := range []string{
		"other", "<notnzb/>", "<nzb>", "<nzb></nzb><other/>", "<nzb/>trailing",
		"<nzb><file></nzb>", "<nzb>&unknown;</nzb>",
		`<!DOCTYPE nzb [<!ENTITY file SYSTEM "file:///synthetic">]><nzb/>`,
		`<!DOCTYPE other><nzb/>`,
		`<!DOCTYPE nzb><!DOCTYPE nzb><nzb/>`,
		`<nzb><!DOCTYPE nzb></nzb>`,
		`<!DOCTYPE nzb SYSTEM "file:///synthetic"><nzb/>`,
		`<!DOCTYPE nzb SYSTEM "https://newzbin.com/DTD/nzb/nzb.dtd'><nzb/>`,
		`<!DOCTYPE nzb SYSTEM "https://newzbin.com.example.test/DTD/nzb/nzb.dtd"><nzb/>`,
		strings.Replace(valid, "www.newzbin.com", "example.test", 1),
		`<nzb xmlns="https://invalid.example/"/>`,
	} {
		if err := ValidateNZB([]byte(data)); !errors.Is(err, ErrInvalid) {
			t.Errorf("accepted malformed document %q, %v", data, err)
		}
	}

	corrupt := compressed(t, "gzip", []byte(valid))
	corrupt[len(corrupt)-5] ^= 0xff
	if _, err := AssembleNZB([][]byte{spotnetArticle(corrupt)}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("invalid gzip checksum: %v", err)
	}
	for _, wrapped := range []struct {
		name          string
		trailerLength int
	}{{"gzip", 8}, {"zlib", 4}} {
		data := compressed(t, wrapped.name, []byte(valid))
		truncated := data[:len(data)-wrapped.trailerLength]
		if _, err := AssembleNZB([][]byte{spotnetArticle(truncated)}); !errors.Is(err, ErrInvalid) {
			t.Errorf("%s without a trailer was accepted as raw deflate: %v", wrapped.name, err)
		}
	}
}

func FuzzDecodeSegments(f *testing.F) {
	f.Add([]byte("=A=B=C=D"), []byte("=D"), false)
	f.Add(yencArticle([]byte("sample"), 0), []byte("sample"), true)
	f.Fuzz(func(t *testing.T, first, second []byte, legacy bool) {
		limits := segmentLimits{2, 4_096, 200, 1_024}
		data, _, err := decodeSegments([][]byte{first, second}, limits, legacy)
		if err == nil && (len(data) == 0 || len(data) > limits.decodedBytes) {
			t.Fatalf("accepted invalid payload size %d", len(data))
		}
	})
}

func FuzzAssembleNZB(f *testing.F) {
	f.Add([]byte("<nzb><file/></nzb>"))
	f.Add([]byte("BZh9untrusted"))
	f.Fuzz(func(t *testing.T, body []byte) {
		result, err := assembleNZB([][]byte{body}, segmentLimits{1, 4_096, 400, 4_096}, 2_048)
		if err == nil {
			if err := ValidateNZB(result); err != nil {
				t.Fatalf("accepted malformed decoded NZB: %v", err)
			}
		}
	})
}

func FuzzValidateImage(f *testing.F) {
	for _, encoded := range []string{pngFixture, webpFixture, webpAnimationFixture, avifFixture} {
		data, err := base64.StdEncoding.DecodeString(encoded)
		if err != nil {
			f.Fatal(err)
		}
		f.Add(data)
	}
	f.Fuzz(func(t *testing.T, data []byte) {
		contentType, err := validateImage(data, 4_096, 256)
		if err == nil && !strings.HasPrefix(contentType, "image/") {
			t.Fatalf("unexpected media type %q", contentType)
		}
	})
}

func fixture(t *testing.T, value string) []byte {
	t.Helper()
	data, err := base64.StdEncoding.DecodeString(value)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func compressed(t *testing.T, format string, data []byte) []byte {
	t.Helper()
	var result bytes.Buffer
	var writer io.WriteCloser
	switch format {
	case "deflate":
		writer, _ = flate.NewWriter(&result, flate.DefaultCompression)
	case "zlib":
		writer = zlib.NewWriter(&result)
	case "gzip":
		writer = gzip.NewWriter(&result)
	}
	if _, err := writer.Write(data); err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	return result.Bytes()
}

func spotnetArticle(data []byte) []byte {
	escaped := strings.NewReplacer("=", "=D", "\r", "=B", "\n", "=C", "\x00", "=A").Replace(string(data))
	return []byte(escaped)
}

func yencArticle(data []byte, number int) []byte {
	var result bytes.Buffer
	if number == 0 {
		fmt.Fprintf(&result, "=ybegin line=128 size=%d name=fixture\r\n", len(data))
	} else {
		fmt.Fprintf(&result, "=ybegin part=%d line=128 size=%d name=fixture\r\n", number, len(data))
		fmt.Fprintf(&result, "=ypart begin=1 end=%d\r\n", len(data))
	}
	for _, value := range data {
		value += 42
		switch value {
		case 0, 9, 10, 13, '.', '=':
			result.WriteByte('=')
			value += 64
		}
		result.WriteByte(value)
	}
	fmt.Fprintf(&result, "\r\n=yend size=%d", len(data))
	if number > 0 {
		fmt.Fprintf(&result, " part=%d pcrc32=%08x", number, crc32.ChecksumIEEE(data))
	}
	return result.Bytes()
}
