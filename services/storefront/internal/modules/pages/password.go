package pages

import (
	"bytes"
	"context"
	"html/template"
	"math"
	"regexp"
	"strconv"
	"strings"

	"tabcommerce.io/domain/siteverification"

	"tabcommerce.io/domain/storefront/checkout"
	"tabcommerce.io/domain/storefront/data"
)

// PasswordView is what the password page shows (storefront-password.md): the merchant's message,
// a failed attempt's error, where a correct password returns the visitor and where the owner signs in.
type PasswordView struct {
	VerificationTags []siteverification.Tag
	Message          string
	Error            string
	ReturnTo         string
	AdminURL         string
	Nonce            string
}

// PasswordShop is the store the password page shows, from its Brand and theme settings.
type PasswordShop struct {
	WithdrawalLink *data.Policy
	Name           string
	Locale         string
	Dir            string
	LogoURL        string
	IconURL        string
	CoverURL       string
	Color          string
	Brand          Brand
	Strings        map[string]string
}

// PasswordPage is the platform's password page, branded with the store's Brand and theme settings
// (one page-data read for the shop alone). Themes do not render it: it is the same trusted
// page for every store, as checkout is.
func (s *Service) PasswordPage(ctx context.Context, req Request, view PasswordView) ([]byte, error) {
	shell, err := s.BrandShell(ctx, req)
	if err != nil {
		return nil, err
	}
	shop := PasswordShop{
		WithdrawalLink: shell.WithdrawalLink,
		Name:           shell.ShopName,
		Locale:         shell.Locale,
		Dir:            shell.Dir,
		IconURL:        shell.IconURL,
		CoverURL:       shell.CoverURL,
		Color:          shell.PrimaryColor,
		Brand:          shell.Brand,
		Strings:        passwordStrings(shell.Translations),
	}
	if shell.Logo != nil {
		shop.LogoURL = shell.Logo.Src
	}
	return BuiltinPasswordPage(shop, view), nil
}

func passwordStrings(translations map[string]string) map[string]string {
	out := map[string]string{}
	for k, v := range translations {
		if name, ok := strings.CutPrefix(k, "password."); ok && v != "" {
			out[name] = v
		}
	}
	return out
}

// hexColor is the only brand colour the fallback colour picker accepts.
var hexColor = regexp.MustCompile(`^#[0-9a-fA-F]{6}$`)

// brandColors: the button colour and the text on it (WCAG relative luminance). A missing or
// near-white brand colour falls back to ink, which stays visible on the white page.
func brandColors(color string) (brand, on string) {
	const ink = "#18181b"
	if !hexColor.MatchString(color) {
		return ink, "#ffffff"
	}
	channel := func(i int) float64 {
		v, _ := strconv.ParseUint(color[i:i+2], 16, 8)
		c := float64(v) / 255
		if c <= 0.03928 {
			return c / 12.92
		}
		return math.Pow((c+0.055)/1.055, 2.4)
	}
	switch l := 0.2126*channel(1) + 0.7152*channel(3) + 0.0722*channel(5); {
	case l > 0.85:
		return ink, "#ffffff"
	case l > 0.45:
		return color, ink
	}
	return color, "#ffffff"
}

func resolvePasswordBrand(shop PasswordShop) template.CSS {
	b := shop.Brand
	if b.Background == "" && b.Surface == "" && b.Text == "" && b.Accent == "" && b.Button == "" && b.HeadingFont == "" && b.BodyFont == "" {
		brand, on := brandColors(shop.Color)
		b = checkout.BrandOf(nil)
		b.Background = "#fafafa"
		b.Surface = "#ffffff"
		b.Text = "#18181b"
		b.Accent = brand
		b.AccentText = on
		b.Button = brand
		b.ButtonText = on
		b.Radius = 10
		return b.CSS()
	}
	return b.CSS()
}

var builtinPassword = template.Must(template.New("password").Parse(`<!doctype html>
<html lang="{{.Lang}}" dir="{{.Dir}}">
<head>{{range .View.VerificationTags}}{{if .Valid}}<meta name="{{.Name}}" content="{{.Content}}">{{end}}{{end}}
<meta charset="utf-8">
<meta name="viewport" content="width=device-width,initial-scale=1">
<meta name="robots" content="noindex">
<title>{{if .Shop.Name}}{{.Shop.Name}}{{else}}{{.T.title}}{{end}}</title>
{{if .Shop.IconURL}}<link rel="icon" href="{{.Shop.IconURL}}">{{end}}
<style{{if .View.Nonce}} nonce="{{.View.Nonce}}"{{end}}>
{{.BrandCSS}}
:root{
  --merqa-canvas:var(--merqa-bg,#fafafa);
  --merqa-card:var(--merqa-surface,#ffffff);
  --merqa-ink:var(--merqa-text,#18181b);
  --merqa-muted:color-mix(in srgb,var(--merqa-ink) 62%,var(--merqa-canvas));
  --merqa-line:color-mix(in srgb,var(--merqa-ink) 12%,var(--merqa-canvas));
  --merqa-line-strong:color-mix(in srgb,var(--merqa-ink) 22%,var(--merqa-canvas));
  --merqa-input-bg:color-mix(in srgb,var(--merqa-card) 85%,var(--merqa-canvas));
  --merqa-fill:color-mix(in srgb,var(--merqa-ink) 5%,var(--merqa-canvas));
  --merqa-ring:color-mix(in srgb,var(--merqa-accent) 22%,transparent);
  --merqa-r:clamp(6px,var(--merqa-radius,10px),14px);
  --merqa-error:#b42318;
  --merqa-error-bg:color-mix(in srgb,#b42318 7%,var(--merqa-card));
}
*,*::before,*::after{box-sizing:border-box}
[hidden]{display:none!important}
html{-webkit-text-size-adjust:100%}
body{margin:0;min-height:100vh;min-height:100dvh;background:var(--merqa-canvas);color:var(--merqa-ink);font-family:var(--merqa-font-body,ui-sans-serif,system-ui,-apple-system,"Segoe UI",Roboto,Arial,sans-serif);font-size:15px;line-height:1.55;-webkit-font-smoothing:antialiased}
button,input{font:inherit;color:inherit}
.page{display:grid;min-height:100vh;min-height:100dvh}
.page--cover{grid-template-columns:minmax(0,1fr) minmax(0,1.12fr);background:var(--merqa-card)}
.page--card{grid-template-rows:1fr;background:var(--merqa-card)}
.panel{display:flex;flex-direction:column;min-height:100%;padding:32px clamp(24px,6vw,64px)}
.page--card .panel{width:100%;max-width:428px;margin-inline:auto;padding:max(48px,14vh) 24px 32px}
.brand{display:flex;align-items:center;gap:16px;min-height:40px}
.page--card .brand{justify-content:flex-start;margin-bottom:24px}
.brand img{display:block;max-height:36px;max-width:190px;width:auto;height:auto;object-fit:contain;object-position:left center}
.brand-name{font-family:var(--merqa-font-heading,var(--merqa-font-body));font-size:20px;font-weight:600;letter-spacing:-.015em}
main{flex:1;display:flex;align-items:center;width:100%;padding:48px 0 40px}
.page--card main{align-items:flex-start;justify-content:flex-start;padding:0 0 40px}
.intro{width:100%;max-width:380px}
h1{margin:0 0 10px;font-family:var(--merqa-font-heading,var(--merqa-font-body));font-size:clamp(26px,3.2vw,34px);line-height:1.14;font-weight:600;letter-spacing:-.025em;text-wrap:balance;overflow-wrap:anywhere}
.page--card h1{font-size:clamp(24px,3vw,28px)}
.lead{margin:0 0 24px;color:var(--merqa-muted);text-wrap:pretty}
label{display:block;margin:0 0 8px;font-size:13px;font-weight:500;color:var(--merqa-ink)}
.field{display:flex;gap:8px;align-items:stretch}
.page--card .field{flex-direction:column;gap:12px}
.input-wrap{position:relative;flex:1 1 auto;min-width:0;display:flex;align-items:center}
input{width:100%;min-width:0;height:46px;padding:0 14px;font:inherit;color:var(--merqa-ink);background:var(--merqa-card);border:1px solid var(--merqa-line-strong);border-radius:var(--merqa-r);outline:none;transition:border-color .15s,box-shadow .15s}
input::placeholder{color:var(--merqa-muted);opacity:.72}
.input-wrap--toggle input{padding-inline-end:44px}
input:hover{border-color:color-mix(in srgb,var(--merqa-ink) 36%,var(--merqa-canvas))}
input:focus{border-color:var(--merqa-accent);box-shadow:0 0 0 1px var(--merqa-accent)}
input[aria-invalid=true]{border-color:var(--merqa-error)}
input[aria-invalid=true]:focus{box-shadow:0 0 0 1px var(--merqa-error)}
.toggle{position:absolute;inset-inline-end:4px;display:grid;place-items:center;width:38px;height:38px;padding:0;border:0;border-radius:calc(var(--merqa-r) - 2px);background:transparent;color:var(--merqa-muted);cursor:pointer;transition:color .15s,background-color .15s}
.toggle:hover{color:var(--merqa-ink);background:var(--merqa-fill)}
.toggle:focus-visible{outline:2px solid var(--merqa-accent);outline-offset:1px}
.submit{position:relative;display:inline-flex;align-items:center;justify-content:center;gap:8px;height:46px;padding:0 22px;font-weight:600;color:var(--merqa-button-text);background:var(--merqa-button);border:0;border-radius:var(--merqa-r);cursor:pointer;white-space:nowrap;transition:opacity .15s,transform .1s}
.submit:hover:not(:disabled){opacity:.9}
.submit:active:not(:disabled){transform:scale(.99)}
.submit:focus-visible{outline:2px solid var(--merqa-accent);outline-offset:2px}
.submit[aria-busy=true]{color:transparent;cursor:progress}
.submit[aria-busy=true]::after{content:"";position:absolute;inset:0;margin:auto;width:18px;height:18px;border-radius:50%;border:2px solid var(--merqa-button-text);border-inline-end-color:transparent;animation:merqa-spin .7s linear infinite}
@keyframes merqa-spin{to{transform:rotate(360deg)}}
.error{display:flex;gap:8px;align-items:flex-start;margin:12px 0 0;padding:10px 12px;border-radius:var(--merqa-r);border:1px solid color-mix(in srgb,var(--merqa-error) 28%,transparent);background:var(--merqa-error-bg);font-size:13px;color:var(--merqa-error)}
.error svg{flex:none;margin-top:2px}
footer{display:flex;justify-content:space-between;flex-wrap:wrap;gap:8px 16px;padding-top:20px;border-top:1px solid var(--merqa-line);font-size:13px;color:var(--merqa-muted)}
footer a{color:inherit;text-decoration:underline;text-decoration-color:var(--merqa-line-strong);text-underline-offset:3px}
footer a:hover{color:var(--merqa-ink)}
.cover{position:relative;margin:14px;margin-inline-start:0;border-radius:clamp(12px,calc(var(--merqa-r) * 1.5),22px);overflow:hidden;background:var(--merqa-fill)}
.cover img{position:absolute;inset:0;width:100%;height:100%;object-fit:cover}
@media (max-width:899px){
  .page--cover{grid-template-columns:1fr;grid-template-rows:auto 1fr}
  .cover{order:-1;margin:12px 12px 0;height:32vh;min-height:200px;max-height:320px}
  .page--cover .panel{padding:24px 20px 28px}
  .page--cover main{align-items:flex-start;padding:24px 0 32px}
}
@media (max-width:479px){
  .page--card .panel{padding:32px 20px 24px}
  .field{flex-direction:column}
  .submit{width:100%}
  input{font-size:16px}
}
@media (prefers-reduced-motion:reduce){*,*::before,*::after{animation-duration:.01ms!important;transition-duration:.01ms!important}}
</style>
</head>
<body>
<div class="page{{if .Shop.CoverURL}} page--cover{{else}} page--card{{end}}">
<div class="panel">
<header class="brand">
{{if .Shop.LogoURL}}<img src="{{.Shop.LogoURL}}" alt="{{.Shop.Name}}">{{else if .Shop.Name}}<span class="brand-name">{{.Shop.Name}}</span>{{else}}<span class="brand-name">{{.T.store}}</span>{{end}}
</header>
<main>
<div class="intro">
<h1>{{if .View.Message}}{{.View.Message}}{{else}}{{.T.heading}}{{end}}</h1>
<p class="lead">{{.T.lead}}</p>
<form method="post" action="/password" novalidate data-merqa-password-form>
<input type="hidden" name="return_to" value="{{.View.ReturnTo}}">
<label for="password">{{.T.label}}</label>
<div class="field">
<div class="input-wrap" data-merqa-wrap>
<input id="password" name="password" type="password" autocomplete="current-password" placeholder="{{.T.placeholder}}" required autofocus{{if .View.Error}} aria-invalid="true" aria-describedby="password-error"{{end}}>
<button type="button" class="toggle" hidden data-merqa-toggle aria-pressed="false" aria-label="{{.T.show}}">
<svg width="18" height="18" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M2.062 12.348a1 1 0 0 1 0-.696 10.75 10.75 0 0 1 19.876 0 1 1 0 0 1 0 .696 10.75 10.75 0 0 1-19.876 0"/><circle cx="12" cy="12" r="3"/></svg>
</button>
</div>
<button type="submit" class="submit" data-merqa-submit>{{.T.submit}}</button>
</div>
{{if .View.Error}}<p class="error" id="password-error" role="alert"><svg width="15" height="15" viewBox="0 0 16 16" aria-hidden="true"><circle cx="8" cy="8" r="7" fill="none" stroke="currentColor" stroke-width="1.5"/><path d="M8 4.5v4.2M8 10.9v.1" stroke="currentColor" stroke-width="1.6" stroke-linecap="round"/></svg><span>{{.View.Error}}</span></p>{{end}}
</form>
</div>
</main>
<footer>{{with .Shop.WithdrawalLink}}<a href="{{.URL}}">{{.Title}}</a>{{end}}<span>{{if .Shop.Name}}&copy; {{.Shop.Name}}{{end}}</span>{{if .View.AdminURL}}<span>{{.T.owner_prompt}} <a href="{{.View.AdminURL}}">{{.T.owner_login}}</a></span>{{end}}</footer>
</div>
{{if .Shop.CoverURL}}<div class="cover"><img src="{{.Shop.CoverURL}}" alt=""></div>{{end}}
</div>
{{if .View.Nonce}}<script nonce="{{.View.Nonce}}">
(()=>{var f=document.querySelector('[data-merqa-password-form]'),i=document.getElementById('password'),t=document.querySelector('[data-merqa-toggle]'),w=document.querySelector('[data-merqa-wrap]'),s=document.querySelector('[data-merqa-submit]'),k='#password=',
o=function(){var h=location.hash,p='';if(h.indexOf(k)!==0)return;history.replaceState(null,'',location.pathname+location.search);try{p=decodeURIComponent(h.slice(k.length));}catch(e){}
if(f&&i&&s&&p){i.value=p;s.setAttribute('aria-busy','true');f.submit();}};
if(t&&i&&w){t.hidden=false;w.classList.add('input-wrap--toggle');t.addEventListener('click',function(){var show=i.type==='password';i.type=show?'text':'password';t.setAttribute('aria-pressed',String(show));t.setAttribute('aria-label',show?{{.ShowHide.Hide}}:{{.ShowHide.Show}});i.focus();});}
if(f&&s){f.addEventListener('submit',function(){if(s.getAttribute('aria-busy')==='true')return;s.setAttribute('aria-busy','true');});}
o();window.addEventListener('hashchange',o);
})();
</script>{{end}}
</body>
</html>`))

var defaultPasswordStrings = map[string]string{
	"title":        "Store",
	"store":        "Store",
	"badge":        "Protected",
	"heading":      "Opening soon",
	"lead":         "This store is password protected. Enter the password to continue.",
	"label":        "Password",
	"placeholder":  "Enter store password",
	"submit":       "Enter",
	"show":         "Show password",
	"hide":         "Hide password",
	"owner_prompt": "Store owner?",
	"owner_login":  "Log in",
}

// BuiltinPasswordPage renders the password page; it needs no theme and no shop data (an empty shop
// shows a neutral page).
func BuiltinPasswordPage(shop PasswordShop, view PasswordView) []byte {
	lang := strings.ReplaceAll(shop.Locale, "_", "-")
	if lang == "" {
		lang = "en"
	}
	dir := shop.Dir
	if dir != "rtl" {
		dir = "ltr"
	}
	t := make(map[string]string, len(defaultPasswordStrings))
	for k, v := range defaultPasswordStrings {
		t[k] = v
	}
	for k, v := range shop.Strings {
		if v != "" {
			t[k] = v
		}
	}
	var b bytes.Buffer
	_ = builtinPassword.Execute(&b, map[string]any{
		"Shop":     shop,
		"View":     view,
		"BrandCSS": resolvePasswordBrand(shop),
		"Lang":     lang,
		"Dir":      dir,
		"T":        t,
		"ShowHide": map[string]string{"Show": t["show"], "Hide": t["hide"]},
	})
	return b.Bytes()
}
