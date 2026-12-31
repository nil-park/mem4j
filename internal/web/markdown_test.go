package web

import (
	"strings"
	"testing"
)

func TestRenderMarkdownKeepsHTMLAsText(t *testing.T) {
	for source, want := range map[string]string{
		"<script>alert(1)</script>":     "<p>&lt;script&gt;alert(1)&lt;/script&gt;</p>",
		"- a <dl> **tag**":              "<ul>\n<li>a &lt;dl&gt; <strong>tag</strong></li>\n</ul>",
		"[x](javascript:alert(1))":      `<p><a href="">x</a></p>`,
		"`<b>`\nnext line":              "<p><code>&lt;b&gt;</code><br>\nnext line</p>",
		"```html\n<img onerror=x>\n```": "<pre><code class=\"language-html\">&lt;img onerror=x&gt;\n</code></pre>",
		"![<b>](x\"onerror=\"alert(1))": "<p>![&lt;b&gt;](x&#34;onerror=&#34;alert(1))</p>",
		"| a |\n| --: |\n| `1` |":       "<table>\n<thead>\n<tr>\n<th align=\"right\">a</th>\n</tr>\n</thead>\n<tbody>\n<tr>\n<td align=\"right\"><code>1</code></td>\n</tr>\n</tbody>\n</table>",
	} {
		got, err := renderMarkdown(source)
		if err != nil {
			t.Fatal(err)
		}
		if strings.TrimSpace(got) != want {
			t.Errorf("%q\ngot  %s\nwant %s", source, got, want)
		}
	}
}
