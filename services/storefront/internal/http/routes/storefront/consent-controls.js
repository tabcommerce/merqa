// Base, checkout and account opt into these controls. Custom themes use the
// same state and events and can supply their own accessible controls. The
// default theme renders its own from 2.6.0; these serve the checkout and
// account pages and themes that still place the host. The shells pass the
// theme's consent.* words on the host (data-words), so a merchant's wording
// reaches these pages; the words below are only for themes without them.
;(function(w,doc) {
  const api = w.MerqaConsent
  // The default theme's words (packages/go/starter/theme/locales, consent.*), for a theme without its own;
  // consent.test.mjs keeps them equal.
  const KEYS = ['title','text','accept','reject','manage','analytics','analytics_text','marketing','marketing_text','save','settings','policy','gpc']
  const WORDS = {
    en: ["Your privacy", "With your permission, this shop uses cookies to see which pages are visited and to measure its ads. You can change your choice at any time.", "Accept all", "Reject all", "Manage choices", "Analytics", "Helps the shop see which pages are visited.", "Marketing", "Lets the shop measure its ads, remember products you viewed and show videos from other sites.", "Save choices", "Privacy settings", "Privacy policy", "Your browser asks shops not to track you, so analytics and marketing stay off."],
    de: ["Ihre Privatsphäre", "Mit Ihrer Erlaubnis verwendet dieser Shop Cookies, um zu sehen, welche Seiten besucht werden, und um seine Werbung zu messen. Sie können Ihre Wahl jederzeit ändern.", "Alle akzeptieren", "Alle ablehnen", "Auswahl anpassen", "Statistik", "Hilft dem Shop zu sehen, welche Seiten besucht werden.", "Marketing", "Erlaubt dem Shop, seine Werbung zu messen, angesehene Produkte zu merken und Videos anderer Websites zu zeigen.", "Auswahl speichern", "Datenschutzeinstellungen", "Datenschutzerklärung", "Ihr Browser bittet Shops, Sie nicht zu verfolgen. Statistik und Marketing bleiben deshalb aus."],
    fr: ["Votre vie privée", "Avec votre accord, cette boutique utilise des cookies pour voir quelles pages sont consultées et mesurer ses publicités. Vous pouvez modifier votre choix à tout moment.", "Tout accepter", "Tout refuser", "Personnaliser", "Statistiques", "Aident la boutique à voir quelles pages sont consultées.", "Marketing", "Permet à la boutique de mesurer ses publicités, de se souvenir des produits consultés et d’afficher des vidéos d’autres sites.", "Enregistrer mes choix", "Paramètres de confidentialité", "Politique de confidentialité", "Votre navigateur demande aux boutiques de ne pas vous suivre : les statistiques et le marketing restent désactivés."],
    es: ["Su privacidad", "Con su permiso, esta tienda utiliza cookies para ver qué páginas se visitan y medir sus anuncios. Puede cambiar su elección en cualquier momento.", "Aceptar todo", "Rechazar todo", "Elegir", "Estadísticas", "Ayudan a la tienda a ver qué páginas se visitan.", "Marketing", "Permite a la tienda medir sus anuncios, recordar los productos que ha visto y mostrar vídeos de otros sitios.", "Guardar elección", "Configuración de privacidad", "Política de privacidad", "Su navegador pide a las tiendas que no le rastreen, por lo que las estadísticas y el marketing permanecen desactivados."],
    ar: ["خصوصيتك", "بإذنك، يستخدم هذا المتجر ملفات تعريف الارتباط لمعرفة الصفحات التي تُزار ولقياس إعلاناته. يمكنك تغيير اختيارك في أي وقت.", "قبول الكل", "رفض الكل", "إدارة الاختيارات", "الإحصاءات", "تساعد المتجر على معرفة الصفحات التي تُزار.", "التسويق", "يتيح للمتجر قياس إعلاناته وتذكّر المنتجات التي شاهدتها وعرض مقاطع فيديو من مواقع أخرى.", "حفظ الاختيارات", "إعدادات الخصوصية", "سياسة الخصوصية", "يطلب متصفحك من المتاجر عدم تتبعك، لذا تبقى الإحصاءات والتسويق متوقفة."],
    ja: ["プライバシーについて", "お客様の許可を得た場合に限り、このショップはどのページが閲覧されたかを把握し、広告の効果を測定するために Cookie を使用します。選択はいつでも変更できます。", "すべて許可", "すべて拒否", "個別に選択", "アクセス解析", "どのページが閲覧されたかをショップが把握するのに役立ちます。", "マーケティング", "広告の効果測定、閲覧した商品の記憶、他サイトの動画の表示に使用します。", "選択を保存", "プライバシー設定", "プライバシーポリシー", "お使いのブラウザがトラッキングしないよう求めているため、アクセス解析とマーケティングは無効のままです。"],
    nl: ["Je privacy", "Met je toestemming gebruikt deze winkel cookies om te zien welke pagina’s worden bezocht en om zijn advertenties te meten. Je kunt je keuze altijd wijzigen.", "Alles accepteren", "Alles weigeren", "Keuzes beheren", "Statistieken", "Laat de winkel zien welke pagina’s worden bezocht.", "Marketing", "Laat de winkel zijn advertenties meten, bekeken producten onthouden en video’s van andere sites tonen.", "Keuzes opslaan", "Privacyinstellingen", "Privacybeleid", "Je browser vraagt winkels je niet te volgen, dus statistieken en marketing blijven uit."],
    pl: ["Twoja prywatność", "Za Twoją zgodą ten sklep używa plików cookie, aby sprawdzać, które strony są odwiedzane, i mierzyć skuteczność swoich reklam. Swój wybór możesz zmienić w każdej chwili.", "Akceptuj wszystkie", "Odrzuć wszystkie", "Dostosuj", "Analityczne", "Pomagają sklepowi sprawdzać, które strony są odwiedzane.", "Marketingowe", "Pozwalają sklepowi mierzyć skuteczność reklam, zapamiętywać oglądane produkty i wyświetlać filmy z innych stron.", "Zapisz wybór", "Ustawienia prywatności", "Polityka prywatności", "Twoja przeglądarka prosi sklepy, aby Cię nie śledziły, dlatego pliki analityczne i marketingowe pozostają wyłączone."],
    it: ["La tua privacy", "Con il tuo consenso, questo negozio usa i cookie per vedere quali pagine vengono visitate e per misurare le sue pubblicità. Puoi cambiare la tua scelta in qualsiasi momento.", "Accetta tutti", "Rifiuta tutti", "Gestisci preferenze", "Statistiche", "Aiutano il negozio a vedere quali pagine vengono visitate.", "Marketing", "Permettono al negozio di misurare le sue pubblicità, ricordare i prodotti che hai visto e mostrare video di altri siti.", "Salva preferenze", "Impostazioni privacy", "Informativa sulla privacy", "Il tuo browser chiede ai negozi di non tracciarti, quindi statistiche e marketing restano disattivati."],
    pt: ["A sua privacidade", "Com a sua autorização, esta loja utiliza cookies para ver que páginas são visitadas e medir os seus anúncios. Pode alterar a sua escolha a qualquer momento.", "Aceitar todos", "Rejeitar todos", "Gerir escolhas", "Estatísticas", "Ajudam a loja a ver que páginas são visitadas.", "Marketing", "Permitem à loja medir os seus anúncios, lembrar os produtos que viu e mostrar vídeos de outros sites.", "Guardar escolhas", "Definições de privacidade", "Política de privacidade", "O seu navegador pede às lojas que não o rastreiem, por isso as estatísticas e o marketing ficam desativados."],
    sv: ["Din integritet", "Med ditt samtycke använder butiken cookies för att se vilka sidor som besöks och mäta sina annonser. Du kan ändra ditt val när som helst.", "Godkänn alla", "Avvisa alla", "Hantera val", "Statistik", "Hjälper butiken att se vilka sidor som besöks.", "Marknadsföring", "Låter butiken mäta sina annonser, komma ihåg produkter du har tittat på och visa videor från andra webbplatser.", "Spara val", "Integritetsinställningar", "Integritetspolicy", "Din webbläsare ber butiker att inte spåra dig, så statistik och marknadsföring förblir avstängda."],
    da: ["Dit privatliv", "Med dit samtykke bruger butikken cookies til at se, hvilke sider der besøges, og til at måle sine annoncer. Du kan altid ændre dit valg.", "Accepter alle", "Afvis alle", "Tilpas valg", "Statistik", "Hjælper butikken med at se, hvilke sider der besøges.", "Marketing", "Lader butikken måle sine annoncer, huske produkter, du har set, og vise videoer fra andre websteder.", "Gem valg", "Indstillinger for privatliv", "Privatlivspolitik", "Din browser beder butikker om ikke at spore dig, så statistik og marketing forbliver slået fra."],
    nb: ["Personvernet ditt", "Med ditt samtykke bruker butikken informasjonskapsler for å se hvilke sider som besøkes, og for å måle annonsene sine. Du kan når som helst endre valget ditt.", "Godta alle", "Avvis alle", "Tilpass valg", "Statistikk", "Hjelper butikken med å se hvilke sider som besøkes.", "Markedsføring", "Lar butikken måle annonsene sine, huske produkter du har sett på, og vise videoer fra andre nettsteder.", "Lagre valg", "Personverninnstillinger", "Personvernerklæring", "Nettleseren din ber butikker om ikke å spore deg, så statistikk og markedsføring forblir slått av."],
    fi: ["Yksityisyytesi", "Luvallasi tämä kauppa käyttää evästeitä nähdäkseen, millä sivuilla käydään, ja mitatakseen mainontaansa. Voit muuttaa valintaasi milloin tahansa.", "Hyväksy kaikki", "Hylkää kaikki", "Muokkaa valintoja", "Analytiikka", "Auttaa kauppaa näkemään, millä sivuilla käydään.", "Markkinointi", "Antaa kaupan mitata mainontaansa, muistaa katselemasi tuotteet ja näyttää videoita muilta sivustoilta.", "Tallenna valinnat", "Yksityisyysasetukset", "Tietosuojaseloste", "Selaimesi pyytää kauppoja olemaan seuraamatta sinua, joten analytiikka ja markkinointi pysyvät pois päältä."],
    cs: ["Vaše soukromí", "S vaším souhlasem tento obchod používá cookies, aby viděl, které stránky jsou navštěvovány, a mohl měřit své reklamy. Svou volbu můžete kdykoli změnit.", "Přijmout vše", "Odmítnout vše", "Upravit volbu", "Analytické", "Pomáhají obchodu zjistit, které stránky jsou navštěvovány.", "Marketingové", "Umožňují obchodu měřit reklamy, pamatovat si produkty, které jste si prohlédli, a zobrazovat videa z jiných webů.", "Uložit volbu", "Nastavení soukromí", "Zásady ochrany osobních údajů", "Váš prohlížeč žádá obchody, aby vás nesledovaly, proto analytické a marketingové cookies zůstávají vypnuté."],
  }
  const style = (node, rules) => { Object.assign(node.style, rules); return node }
  // hidden alone loses to an inline display, and the shells' stylesheets do not all reset [hidden].
  const visible = (node, on, display = '') => { node.hidden = !on; node.style.display = on ? display : 'none'; return node }
  function mount() {
    const host = doc.querySelector('[data-merqa-consent-controls]')
    if (!host) return
    // Nynorsk and plain Norwegian read the Bokmål words, as the theme's locale fallback does (CLDR parent "no").
    const lang = String(doc.documentElement.lang || '').slice(0, 2).toLowerCase()
    const list = WORDS[{ nn: 'nb', no: 'nb' }[lang] || lang] || WORDS.en
    // The shell passes the theme's own consent.* words (a merchant's edit included); the built-in words fill the rest.
    let theme = {}
    try { theme = JSON.parse(host.dataset.words || '{}') || {} } catch (_) { theme = {} }
    const words = Object.fromEntries(KEYS.map((key, i) => [key, typeof theme[key] === 'string' && theme[key].trim() ? theme[key] : list[i]]))
    function element(tag,parent,text) {
      const node=doc.createElement(tag)
      if (text) node.textContent=text
      parent.appendChild(node)
      return node
    }
    // Accept all and Reject all share one look; each records the whole choice in one click.
    const solid = {background:'var(--merqa-button, #111)',color:'var(--merqa-button-text, #fff)',border:'1px solid var(--merqa-button, #111)'}
    const plain = {background:'transparent',color:'inherit',border:'1px solid color-mix(in srgb, currentColor 30%, transparent)'}
    const link = {background:'none',border:'0',padding:'0',color:'inherit',font:'inherit',fontWeight:'500',textDecoration:'underline',textUnderlineOffset:'0.2em',cursor:'pointer'}
    function button(parent,text,click,look) {
      const node=style(element('button',parent,text),look===link?link:{...look,padding:'9px 12px',borderRadius:'var(--merqa-radius, 8px)',font:'inherit',fontWeight:'500',cursor:'pointer',minHeight:'40px'})
      node.type='button'
      node.addEventListener('click',click)
      return node
    }
    const control=(doc.querySelector('[data-merqa-consent-entry]')||host).querySelector('button')
    const wide = w.matchMedia?.('(min-width: 48rem)').matches
    // Not a wall: a non-modal panel at the bottom. While it is open the page keeps its height at the end
    // (--merqa-consent-space), so the order button can always be scrolled above it, and the phone pay bar sits above
    // it. On wide screens a shell whose primary column is at the start (checkout, pay, receipt) puts it at the end,
    // over the summary, never over the pay button (data-side="end").
    const end = host.dataset.side === 'end'
    const dialog=style(element('dialog',host),{position:'fixed',zIndex:'2147483000',insetBlockEnd:wide?'16px':'12px',insetInline:wide?(end?'auto 16px':'16px auto'):'12px',width:wide?'min(28rem, calc(100vw - 32px))':'auto',margin:'0',
      maxHeight:'calc(100dvh - 24px)',overflowY:'auto',boxSizing:'border-box',padding:'16px',borderRadius:'12px',border:'1px solid color-mix(in srgb, currentColor 14%, transparent)',
      background:'var(--merqa-panel, var(--merqa-bg, #fff))',color:'var(--merqa-text, #111)',boxShadow:'0 8px 30px rgb(0 0 0 / 0.18)',font:'14px/1.45 var(--merqa-font-body, system-ui, sans-serif)',textAlign:'start',outline:'none'})
    dialog.setAttribute('aria-labelledby','merqa-consent-title')
    dialog.tabIndex=-1
    const title=style(element('h2',dialog,words.title),{margin:'0 0 4px',fontSize:'15px',fontWeight:'600'})
    title.id='merqa-consent-title'
    const summary=style(element('p',dialog),{margin:'0 0 8px',opacity:'0.85'})
    const text=element('span',summary,words.text)
    // The privacy policy and Manage choices on one line, as the theme's banner has them.
    const links=style(element('p',dialog),{display:'flex',flexWrap:'wrap',gap:'4px 20px',margin:'0 0 12px'})
    if (host.dataset.privacyUrl) {
      const policy=style(element('a',links,words.policy),{color:'inherit',fontWeight:'500',textDecoration:'underline',textUnderlineOffset:'0.2em'})
      policy.href=host.dataset.privacyUrl
    }
    const details=style(element('div',dialog),{gap:'12px',margin:'0 0 12px'})
    const option = name => {
      const row=style(element('label',details),{display:'flex',gap:'12px',alignItems:'center',justifyContent:'space-between',cursor:'pointer'})
      const copy=element('span',row)
      style(element('strong',copy,words[name]),{display:'block',fontWeight:'500'})
      style(element('span',copy,words[name+'_text']),{display:'block',fontSize:'13px',opacity:'0.8'})
      const input=style(element('input',row),{width:'20px',height:'20px',flex:'none',accentColor:'var(--merqa-button, #111)'})
      input.type='checkbox'
      input.setAttribute('role','switch')
      return input
    }
    const analytics=option('analytics'), marketing=option('marketing')
    const actions=style(element('div',dialog),{display:'grid',gridTemplateColumns:'1fr 1fr',gap:'8px'})
    const choose=(a,m)=>{ api.set({analytics:a,marketing:m}); hide(); control?.focus() }
    button(actions,words.reject,()=>choose(false,false),solid)
    const accept=button(actions,words.accept,()=>choose(true,true),solid)
    const manage=button(links,words.manage,()=>{ visible(details,true,'grid'); visible(manage,false); visible(save,true); space(); analytics.focus() },link)
    const save=style(button(actions,words.save,()=>choose(analytics.checked,marketing.checked),plain),{gridColumn:'1 / -1'})
    visible(details,false); visible(save,false)
    const space = () => doc.documentElement.style.setProperty('--merqa-consent-space', dialog.open ? Math.ceil((w.innerHeight||0) - (dialog.getBoundingClientRect?.().top ?? w.innerHeight ?? 0))+'px' : '0px')
    function hide() { dialog.close(); space() }
    function show() {
      const state=api.get(), locked=state.mode==='required' && (w.navigator?.globalPrivacyControl===true || w.__merqaGPC===true)
      analytics.checked=state.analytics
      marketing.checked=state.marketing
      accept.disabled=analytics.disabled=marketing.disabled=locked
      text.textContent=locked?words.gpc:words.text
      // "With your permission…" is the asking market's sentence; where the market does not ask, the choices speak for themselves.
      visible(summary,state.mode==='required')
      // From the page's control the choices open in full; a first visit where the market asks starts with the two answers.
      const full=state.decided || state.mode!=='required'
      visible(details,full,'grid'); visible(manage,!full); visible(save,full)
      if (!dialog.open) { dialog.show(); api.shown(); space(); dialog.focus?.({preventScroll:true}) }
    }
    doc.addEventListener('merqa:consent-open',show)
    const state=api.get()
    if (host.dataset.open === 'true' || (state.mode==='required' && !state.decided)) show()
  }
  mount()
})(window,document)
