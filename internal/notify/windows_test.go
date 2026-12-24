//go:build windows

package notify

import (
	"strings"
	"testing"
)

func TestBuildToastXML(t *testing.T) {
	xml := buildToastXML(`A & <B> "C"`, `line1 & <2>`, `C:\Users\a b\icon.png`, true)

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

	plain := buildToastXML("t", "m", "", false)

	if strings.Contains(plain, "<audio") || strings.Contains(plain, "<image") {
		t.Fatalf("unexpected audio/image in plain toast: %s", plain)
	}
}
