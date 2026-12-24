//go:build windows

package notify

import (
	"strings"
	"testing"
)

func TestBuildToastXML(t *testing.T) {
	xml := buildToastXML(`A & <B> "C"`, `line1 & <2>`, `C:\Users\a b\icon.png`, true, "https://example.com/?a=1&b=2")

	if !strings.Contains(xml, `template="ToastGeneric"`) {
		t.Fatalf("missing ToastGeneric template: %s", xml)
	}

	if !strings.Contains(xml, "A &amp; &lt;B&gt; &#34;C&#34;") {
		t.Fatalf("title not XML-escaped: %s", xml)
	}

	if !strings.Contains(xml, "line1 &amp; &lt;2&gt;") {
		t.Fatalf("message not XML-escaped: %s", xml)
	}

	if !strings.Contains(xml, `src="file:///C:/Users/a%20b/icon.png"`) {
		t.Fatalf("icon URI not encoded: %s", xml)
	}

	if !strings.Contains(xml, `<audio silent="true"/>`) {
		t.Fatalf("missing silent audio: %s", xml)
	}

	if !strings.Contains(xml, `activationType="protocol" arguments="https://example.com/?a=1&amp;b=2"`) {
		t.Fatalf("missing protocol activation: %s", xml)
	}

	plain := buildToastXML("t", "m", "", false, "")

	if strings.Contains(plain, "<audio") || strings.Contains(plain, "<image") || strings.Contains(plain, "<action") {
		t.Fatalf("unexpected audio/image/action in plain toast: %s", plain)
	}
}
