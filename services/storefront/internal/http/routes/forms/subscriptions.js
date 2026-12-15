(() => {
  // Older Safari has no AbortSignal.timeout.
  const timeoutSignal = (ms) => {
    if (typeof AbortSignal.timeout === 'function') return AbortSignal.timeout(ms);
    const controller = new AbortController();
    setTimeout(() => controller.abort(), ms);
    return controller.signal;
  };

  const button = document.getElementById('action'), status = document.getElementById('status');
  let action, token, generation = 0;
  function openLink() {
    const params = new URLSearchParams(location.hash.slice(1));
    action = params.has('confirm') ? 'confirm' : 'unsubscribe';
    token = params.get(action); generation++;
    // Keep capabilities only in page memory, never analytics, storage or outgoing URLs.
    history.replaceState(null, '', location.pathname);
    button.hidden = true; button.disabled = false;
    status.textContent = 'Open the link in your subscription email to continue.';
    if (!token || !/^[a-f0-9]{64}$/.test(token)) return;
    button.hidden = false;
    button.textContent = action === 'confirm' ? 'Confirm subscription' : 'Unsubscribe';
    status.textContent = action === 'confirm' ? 'Confirm that you want to receive newsletter emails from this store.' : 'Confirm that you want to stop receiving newsletter emails from this store.';
  }
  window.addEventListener('hashchange', openLink);
  openLink();
  button.addEventListener('click', async () => {
    const current = generation;
    button.disabled = true;
    try {
      const response = await fetch('/api/storefront/v1/forms/subscription?locale=' + encodeURIComponent(document.documentElement.lang), { method: 'POST', credentials: 'same-origin', cache: 'no-store', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ action, token }), signal: timeoutSignal(15000) });
      const result = await response.json();
      if (current !== generation) return;
      // A password-protected store (confirming is behind its password): enter it first. The token stays out of the
      // address (never a query string), so the email link is opened again afterwards.
      if (response.status === 401 && result.error === 'password_required') {
        location.assign('/password?return_to=' + encodeURIComponent(location.pathname));
        return;
      }
      if (!response.ok) throw new Error(result.error?.message || result.detail || 'Subscription could not be updated. Please retry.');
      if (!['subscribed', 'unsubscribed'].includes(result.data?.state)) throw new Error('Subscription result unavailable. Please retry.');
      status.textContent = result.data.state === 'subscribed' ? 'Your newsletter subscription is confirmed.' : 'You have been unsubscribed.';
      button.hidden = true;
    } catch (error) { if (current === generation) status.textContent = error.message || 'Subscription unavailable. Please retry.'; }
    finally { if (current === generation) button.disabled = false; }
  });
})();
