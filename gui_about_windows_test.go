//go:build windows

package main

import "testing"

// TestAboutLayoutFitsBody 固定关于页的垂直预算。页面不滚动，卡片、链接区、
// 四行底部声明与右下助力说明都必须留在内容区，且声明不能压到助力说明。
func TestAboutLayoutFitsBody(t *testing.T) {
	c1, c2, c3, links, footer := aboutLayout(shellBodyY)

	if c1 != shellBodyY {
		t.Fatalf("first card starts at %v, want the body top %v", c1, shellBodyY)
	}
	for i, got := range []float64{c2, c3} {
		want := c1 + float64(i+1)*(aboutCardH+aboutGap)
		if got != want {
			t.Fatalf("card %d starts at %v, want %v", i+2, got, want)
		}
	}
	if want := c3 + aboutCardH + aboutGap; links != want {
		t.Fatalf("link card starts at %v, want %v", links, want)
	}
	if want := links + aboutLinkH + aboutFootG; footer != want {
		t.Fatalf("footer starts at %v, want %v", footer, want)
	}

	bodyBottom := shellBodyY + shellBodyH
	// 底部声明第一行与原正文同样高，其余四行从 +20 开始，每行步进 18px。
	footerBottom := footer + 74 + 18
	if footerBottom > bodyBottom {
		t.Fatalf("底部声明结束于 %v，超出内容区底边 %v", footerBottom, bodyBottom)
	}
	creditY := aboutCreditY(shellBodyY)
	if creditY+aboutCreditHeight != bodyBottom {
		t.Fatalf("助力说明未贴合内容区底边：credit=%v bodyBottom=%v", creditY+aboutCreditHeight, bodyBottom)
	}
	if footerBottom > creditY {
		t.Fatalf("底部声明结束于 %v，压到右下角助力说明顶部 %v", footerBottom, creditY)
	}
	if top := footer - 7; top < links+aboutLinkH {
		t.Fatalf("footer rule at %v overlaps the link card ending at %v", top, links+aboutLinkH)
	}

	// Link card: title band, then five rows. The last row stays inside.
	linkLast := links + 34 + 4*aboutLinkStep + 18
	if linkLast > links+aboutLinkH {
		t.Fatalf("last link row ends at %v, card ends at %v", linkLast, links+aboutLinkH)
	}

	// Card internals: the action row shares the title line, and the two field
	// rows must start below it without leaving the card.
	btnBottom := c1 + aboutBtnTop + aboutBtnH
	fieldTop := c1 + 34
	if btnBottom > fieldTop {
		t.Fatalf("actions end at %v, fields start at %v", btnBottom, fieldTop)
	}
	fieldBottom := fieldTop + aboutKVStep + 20
	if fieldBottom > c1+aboutCardH {
		t.Fatalf("last field row ends at %v, card ends at %v", fieldBottom, c1+aboutCardH)
	}
}

// TestAboutCopyWithCredit 固定本次界面文字原样，防止后续统一改写时遗漏
// 其中的 AI 环境、自愿者端点、现有能力和右下角助力说明。
func TestAboutCopyWithCredit(t *testing.T) {
	if aboutSubtitle != "本程序开源许可·核心引擎哈希值校验" {
		t.Fatalf("关于页副标题错误：%q", aboutSubtitle)
	}
	if aboutFreeLine != "本程序开源免费，可前往发布主页下载。程序仅供学习人工智能系统使用，遵守所在地法律法规" {
		t.Fatalf("底部开源说明错误：%q", aboutFreeLine)
	}
	if aboutPrivacyLine1 != "本程序只在你的设备上配置一条适配AI环境的私有隧道，" ||
		aboutPrivacyLine2 != "不提供、不代理任何服务器资源，部分出口落地地区存在自愿者提供的端点服务，" ||
		aboutPrivacyLine3 != "注意保护个人隐私。" ||
		aboutPrivacyLine4 != "程序按《现有能力》提供，不对可用性、带宽、速度、适用性做任何承诺。酌情使用！" {
		t.Fatal("底部隐私与能力声明与需求不一致")
	}
	if aboutCreditLine != "本版软件由开源大模型DeepSeek、闭源大模型ChatGPT的代理CodeX和开源软件cc-switch助力" {
		t.Fatalf("右下角助力说明错误：%q", aboutCreditLine)
	}
}

// TestAboutWidthsFit checks the single-column card at the default grid and a wide
// window: the title, the action pair and the two field columns all have to fit
// inside the card's padded width.
func TestAboutWidthsFit(t *testing.T) {
	for _, w := range []float64{858, 1200, 1600} {
		// Actions: two chips at the minimum width plus the gap and right padding.
		actsW := 80*2 + aboutBtnGap + aboutBtnPadR
		if title := 200.0; title+actsW > w-32 {
			t.Fatalf("width %v: title %v and actions %v collide", w, title, actsW)
		}
		// Fields: two label/value pairs with the gap between them.
		colW := (w - 32 - aboutFieldGap) / 2
		if colW < aboutFieldCol+120 {
			t.Fatalf("width %v: field column %v leaves %v for a value", w, colW, colW-aboutFieldCol)
		}
		// Link rows: label column plus a readable address column.
		if got := w - 140; got < 300 {
			t.Fatalf("width %v: link address column is only %v", w, got)
		}
	}
}

// TestAboutLinksAreGitHub pins the rule this page was rewritten for: no local
// path, every row a GitHub address.
func TestAboutLinksAreGitHub(t *testing.T) {
	links := aboutLinks()
	if len(links) == 0 {
		t.Fatal("no links")
	}
	for _, ln := range links {
		if ln.id == "" || ln.label == "" {
			t.Fatalf("incomplete link: %+v", ln)
		}
		if got := shortURL(ln.url); len(got) < len("github.com/") || got[:len("github.com/")] != "github.com/" {
			t.Fatalf("%s: %q is not a github.com address", ln.id, ln.url)
		}
	}
}
