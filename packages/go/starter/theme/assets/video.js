const mediaAllowed = state => state ? state.marketing : document.querySelector?.('meta[name="merqa-consent"]')?.content !== 'required';

// Videos load the player only when asked (architecture §2.1: links only, cover first).
document.addEventListener('click', (event) => {
  const play = event.target.closest('[data-video-play]');
  if (!play) return;
  const template = play.parentElement.querySelector('[data-video-embed]');
  if (!template) return;
  const consent = window.MerqaConsent;
  if (!mediaAllowed(consent?.get())) { consent?.open(); return; }
  const player = template.content.firstElementChild?.cloneNode(true);
  if (player) { player.dataset.consentPlayer = ''; template.after(player); play.hidden = true; }
});

// Start observing background videos only when the permitted media exists.
let observer;
function watchBackground(video) {
  if (!video.matches('video[data-background-video]') || !window.IntersectionObserver) return;
  const reduced = window.matchMedia('(prefers-reduced-motion: reduce)');
  observer ||= new IntersectionObserver(entries => entries.forEach(entry => {
    if (entry.isIntersecting && !reduced.matches) entry.target.play().catch(() => {});
    else entry.target.pause();
  }));
  observer.observe(video);
}

// External block media is inert HTML in required markets, including on cached pages.
const refreshConsentMedia = () => {
  const state = window.MerqaConsent?.get();
  const allowed = mediaAllowed(state);
  document.querySelectorAll('template[data-consent-media]').forEach(template => {
    const live = template.nextElementSibling;
    if (live?.hasAttribute('data-consent-player')) { if (!allowed) { observer?.unobserve(live); live.remove(); } return; }
    if (allowed) {
      const media = template.content.firstElementChild?.cloneNode(true);
      if (media) { media.dataset.consentPlayer = ''; template.after(media); watchBackground(media); }
    }
  });
  if (!allowed) document.querySelectorAll('[data-video] [data-consent-player]').forEach(player => {
    player.parentElement.querySelector('[data-video-play]').hidden = false;
    player.remove();
  });
};
document.addEventListener('merqa:consent-change',refreshConsentMedia);
document.addEventListener('merqa:content',refreshConsentMedia);
refreshConsentMedia();
