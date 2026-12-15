(() => {
  const CHECK_SVG = '<svg viewBox="0 0 16 16" aria-hidden="true" focusable="false"><circle cx="8" cy="8" r="7" fill="currentColor"/><path d="m5.6 8.1 1.6 1.6 3.2-3.3" fill="none" stroke-width="1.5" stroke-linecap="round" stroke-linejoin="round"/></svg>';

  const CLOSE_SVG = '<svg viewBox="0 0 24 24" aria-hidden="true" focusable="false"><path d="M7 7l10 10M17 7 7 17"/></svg>';

  const safeMediaURL = (raw) => {
    if (typeof raw !== 'string' || !raw) return '';
    try {
      const parsed = new URL(raw, window.location.href);
      if (parsed.protocol === 'https:' || parsed.protocol === 'http:') return parsed.href;
    } catch {
      return '';
    }
    return '';
  };

  const el = (tag, cls, text) => {
    const node = document.createElement(tag);
    if (cls) node.className = cls;
    if (text !== undefined) node.textContent = text;
    return node;
  };

  const dateFormat = (() => {
    try {
      return new Intl.DateTimeFormat(document.documentElement.lang || undefined, { year: 'numeric', month: 'short', day: 'numeric' });
    } catch {
      return null;
    }
  })();
  const formatDate = (raw) => {
    const d = new Date(raw);
    if (!dateFormat || Number.isNaN(d.getTime())) return String(raw).slice(0, 10);
    return dateFormat.format(d);
  };

  const mount = (root) => {
    if (root.dataset.merqaRevMounted === '1') return;
    root.dataset.merqaRevMounted = '1';

    const labels = root.dataset;
    const productId = Number(labels.productId);
    const list = root.querySelector('[data-merqa-rev-list]');
    const moreWrap = root.querySelector('[data-merqa-rev-more-wrap]');
    const moreBtn = root.querySelector('[data-merqa-rev-more]');
    const filterBtns = root.querySelectorAll('[data-merqa-rev-filter-rating]');
    const mediaBtn = root.querySelector('[data-merqa-rev-filter-media]');
    const activeChip = root.querySelector('[data-merqa-rev-active-rating]');
    const writeDialog = root.querySelector('[data-merqa-rev-write-dialog]');
    const writeNotice = root.querySelector('[data-merqa-rev-write-notice]');
    const writeLoading = root.querySelector('[data-merqa-rev-write-loading]');
    const submitForm = root.querySelector('[data-merqa-rev-submit-form]');
    const linkForm = root.querySelector('[data-merqa-rev-link-form]');
    const lightbox = root.querySelector('[data-merqa-rev-lightbox-dialog]');
    const lightboxImg = root.querySelector('[data-merqa-rev-lightbox-img]');
    const ratingLabels = (labels.labelRating || '').split('|');

    let page = Number(labels.page) || 1;
    let pages = Number(labels.pages) || 1;
    let ratingFilter = 0;
    let mediaOnly = false;
    let generation = 0;

    root.querySelectorAll('time.merqa-rev-date[datetime]').forEach((t) => { t.textContent = formatDate(t.getAttribute('datetime')); });

    const starsLabel = (n) => (labels.labelStars || '%r out of 5 stars').replace('%r', String(n));

    const renderItem = (item) => {
      const card = el('article', 'merqa-rev-item');
      const meta = el('div', 'merqa-rev-item-meta');
      const stars = el('span', 'merqa-rev-stars');
      stars.style.setProperty('--merqa-rev-rating', String(Number(item.rating) || 0));
      stars.setAttribute('role', 'img');
      stars.setAttribute('aria-label', starsLabel(Number(item.rating) || 0));
      meta.append(stars);
      if (item.created_at) {
        const time = el('time', 'merqa-rev-date', formatDate(item.created_at));
        time.dateTime = String(item.created_at);
        meta.append(time);
      }
      const author = el('p', 'merqa-rev-author');
      author.append(el('span', 'merqa-rev-author-name', item.reviewer || ''));
      if (item.verified) {
        const badge = el('span', 'merqa-rev-verified');
        badge.innerHTML = CHECK_SVG; // constant markup, no user data
        badge.append(labels.labelVerified || 'Verified buyer');
        author.append(badge);
      }
      card.append(meta, author);
      if (item.title) card.append(el('p', 'merqa-rev-title', item.title));
      card.append(el('p', 'merqa-rev-body', item.text || ''));

      if (Array.isArray(item.media) && item.media.length > 0) {
        const grid = el('div', 'merqa-rev-media');
        for (const m of item.media) {
          const url = safeMediaURL(m && m.url);
          if (!url) continue;
          if (typeof m.mime_type === 'string' && m.mime_type.startsWith('video/')) {
            const video = el('video', 'merqa-rev-thumb');
            video.src = url;
            video.controls = true;
            video.preload = 'metadata';
            grid.append(video);
          } else {
            const btn = el('button', 'merqa-rev-thumb');
            btn.type = 'button';
            btn.dataset.merqaRevLightbox = url;
            btn.setAttribute('aria-label', labels.labelOpenPhoto || 'Open photo');
            const img = el('img');
            img.src = url;
            img.alt = m.name || '';
            img.loading = 'lazy';
            btn.append(img);
            grid.append(btn);
          }
        }
        if (grid.children.length > 0) card.append(grid);
      }

      if (Array.isArray(item.replies)) {
        for (const reply of item.replies) {
          const box = el('div', 'merqa-rev-reply');
          box.append(
            el('p', 'merqa-rev-reply-author', (labels.labelReplyFrom || 'Reply from %n').replace('%n', reply.reviewer || '')),
            el('p', 'merqa-rev-reply-body', reply.text || ''),
          );
          card.append(box);
        }
      }
      return card;
    };

    const syncMore = () => {
      if (moreWrap) moreWrap.hidden = page >= pages;
    };

    const syncFilters = () => {
      filterBtns.forEach((btn) => {
        const val = Number(btn.getAttribute('data-merqa-rev-filter-rating') || '0');
        btn.setAttribute('aria-pressed', String(val === ratingFilter && !(val === 0 && mediaOnly)));
      });
      if (mediaBtn) mediaBtn.setAttribute('aria-pressed', String(mediaOnly));
      // A rating picked from the breakdown bars shows as a removable chip.
      if (activeChip) {
        const fromBars = ratingFilter > 0 && !root.querySelector(`.merqa-rev-chip[data-merqa-rev-filter-rating="${ratingFilter}"]`);
        activeChip.hidden = !fromBars;
        if (fromBars) {
          activeChip.innerHTML = CLOSE_SVG; // constant markup
          activeChip.prepend((labels.labelStarFilter || '%s stars').replace('%s', String(ratingFilter)));
          activeChip.setAttribute('aria-label', `${labels.labelClearFilter || 'Clear filter'}: ${activeChip.textContent}`);
        }
      }
    };

    const resetFilters = () => {
      ratingFilter = 0;
      mediaOnly = false;
      syncFilters();
      void load(1, false);
    };

    const showMessage = (text, action, onAction) => {
      const box = el('p', 'merqa-rev-filter-empty', text);
      if (action) {
        const btn = el('button', 'merqa-rev-link', action);
        btn.type = 'button';
        btn.addEventListener('click', onAction);
        box.append(btn);
      }
      list.replaceChildren(box);
    };

    const load = async (nextPage, append) => {
      if (!list) return;
      const current = ++generation;
      if (append && moreBtn) moreBtn.setAttribute('aria-busy', 'true');
      else list.setAttribute('aria-busy', 'true');
      try {
        const res = await fetch('/api/storefront/v1/reviews', {
          method: 'POST',
          headers: { 'Content-Type': 'application/json' },
          body: JSON.stringify({
            product_id: productId,
            page: nextPage,
            rating: ratingFilter || undefined,
            media_only: mediaOnly || undefined,
          }),
        });
        const payload = await res.json();
        if (current !== generation) return;
        if (!res.ok) throw new Error('reviews_failed');
        const data = payload.data || {};
        const items = Array.isArray(data.items) ? data.items : [];
        page = nextPage;
        pages = Math.max(1, Number(data.pages) || 1);
        if (!append && items.length === 0) {
          showMessage(labels.labelEmptyFiltered || 'No reviews match this filter.', labels.labelClear || null, resetFilters);
        } else {
          const nodes = items.map(renderItem);
          if (append) list.append(...nodes);
          else list.replaceChildren(...nodes);
        }
        syncMore();
      } catch {
        if (current !== generation) return;
        if (append) {
          syncMore();
        } else {
          showMessage(labels.labelError || 'Reviews could not be loaded right now.', labels.labelRetry || 'Try again', () => void load(nextPage, false));
          if (moreWrap) moreWrap.hidden = true;
        }
      } finally {
        if (current === generation) {
          list.removeAttribute('aria-busy');
          if (moreBtn) moreBtn.removeAttribute('aria-busy');
        }
      }
    };

    filterBtns.forEach((btn) => {
      btn.addEventListener('click', () => {
        const val = Number(btn.getAttribute('data-merqa-rev-filter-rating') || '0');
        if (val === 0) mediaOnly = false;
        // Tapping the active breakdown bar again clears the rating filter.
        ratingFilter = val !== 0 && val === ratingFilter && btn.classList.contains('merqa-rev-bar') ? 0 : val;
        syncFilters();
        void load(1, false);
      });
    });
    if (mediaBtn) {
      mediaBtn.addEventListener('click', () => {
        mediaOnly = !mediaOnly;
        syncFilters();
        void load(1, false);
      });
    }
    if (activeChip) {
      activeChip.addEventListener('click', () => {
        ratingFilter = 0;
        syncFilters();
        void load(1, false);
      });
    }
    if (moreBtn) moreBtn.addEventListener('click', () => void load(page + 1, true));

    // Dialogs: close button, backdrop click.
    root.querySelectorAll('[data-merqa-rev-close-dialog]').forEach((btn) => {
      btn.addEventListener('click', () => btn.closest('dialog')?.close());
    });
    root.querySelectorAll('dialog').forEach((dlg) => {
      dlg.addEventListener('click', (ev) => {
        // The lightbox closes on its dark surround; the photo, its buttons and its caption keep it open.
        const keep = dlg === lightbox && ev.target instanceof Element && ev.target.closest('.merqa-rev-lightbox-img, .merqa-rev-icon-btn, .merqa-rev-lightbox-caption');
        if (ev.target === dlg || (dlg === lightbox && !keep)) dlg.close();
      });
    });

    // Photo viewer: steps through the photos of the review that was opened (videos play in the list).
    const lightboxCount = root.querySelector('[data-merqa-rev-lightbox-count]');
    const lightboxReview = root.querySelector('[data-merqa-rev-lightbox-review]');
    const stepButtons = root.querySelectorAll('[data-merqa-rev-lightbox-step]');
    let photos = [];
    let photoAt = 0;
    const showPhoto = (index) => {
      if (!photos.length || !lightboxImg) return;
      photoAt = (index + photos.length) % photos.length;
      const p = photos[photoAt];
      lightboxImg.src = p.url;
      lightboxImg.alt = p.alt;
      const many = photos.length > 1;
      stepButtons.forEach((b) => { b.hidden = !many; });
      if (lightboxCount) lightboxCount.textContent = many ? (labels.labelPhotoCount || '%i / %t').replace('%i', String(photoAt + 1)).replace('%t', String(photos.length)) : '';
      // Warm the neighbours so stepping is instant.
      if (many) [photoAt + 1, photoAt - 1].forEach((i) => { const n = photos[(i + photos.length) % photos.length]; if (n) new Image().src = n.url; });
    };
    const reviewCaption = (item) => {
      if (!lightboxReview) return;
      lightboxReview.replaceChildren();
      if (!item) return;
      const head = el('span', 'merqa-rev-lightbox-meta');
      const stars = item.querySelector('.merqa-rev-stars')?.cloneNode(true);
      if (stars) head.append(stars);
      const name = item.querySelector('.merqa-rev-author-name')?.textContent || '';
      if (name) head.append(el('span', 'merqa-rev-lightbox-author', name));
      lightboxReview.append(head);
      const body = item.querySelector('.merqa-rev-body')?.textContent || '';
      if (body) lightboxReview.append(el('span', 'merqa-rev-lightbox-text', body));
    };
    stepButtons.forEach((b) => b.addEventListener('click', () => showPhoto(photoAt + Number(b.dataset.merqaRevLightboxStep))));
    lightbox?.addEventListener('keydown', (ev) => {
      if (photos.length < 2 || (ev.key !== 'ArrowLeft' && ev.key !== 'ArrowRight')) return;
      const forward = (ev.key === 'ArrowRight') !== (getComputedStyle(lightbox).direction === 'rtl');
      ev.preventDefault();
      showPhoto(photoAt + (forward ? 1 : -1));
    });
    // Swipe on touch screens: a mostly horizontal drag of 40px or more steps once.
    let swipeX = null;
    let swipeY = 0;
    const stage = root.querySelector('[data-merqa-rev-lightbox-stage]');
    stage?.addEventListener('pointerdown', (ev) => { if (ev.pointerType !== 'mouse') { swipeX = ev.clientX; swipeY = ev.clientY; } });
    stage?.addEventListener('pointerup', (ev) => {
      if (swipeX === null) return;
      const dx = ev.clientX - swipeX;
      const dy = ev.clientY - swipeY;
      swipeX = null;
      if (photos.length < 2 || Math.abs(dx) < 40 || Math.abs(dx) < Math.abs(dy)) return;
      const rtl = getComputedStyle(lightbox).direction === 'rtl';
      showPhoto(photoAt + ((dx < 0) !== rtl ? 1 : -1));
    });
    lightbox?.addEventListener('close', () => { photos = []; if (lightboxImg) lightboxImg.removeAttribute('src'); });

    root.addEventListener('click', (ev) => {
      const thumb = ev.target instanceof Element ? ev.target.closest('[data-merqa-rev-lightbox]') : null;
      if (!thumb || !lightbox || !lightboxImg) return;
      const item = thumb.closest('.merqa-rev-item');
      const thumbs = Array.from((item || thumb.parentElement).querySelectorAll('[data-merqa-rev-lightbox]'));
      photos = thumbs
        .map((t) => ({ url: safeMediaURL(t.getAttribute('data-merqa-rev-lightbox')), alt: t.querySelector('img')?.alt || '' }))
        .filter((p) => p.url);
      const start = photos.findIndex((p) => p.url === safeMediaURL(thumb.getAttribute('data-merqa-rev-lightbox')));
      if (start < 0) return;
      reviewCaption(item);
      showPhoto(start);
      lightbox.showModal();
    });

    // Star picker: native radios for keyboard and screen readers, painted stars on top.
    const picker = root.querySelector('[data-merqa-rev-star-picker]');
    const hint = root.querySelector('[data-merqa-rev-picker-hint]');
    const starLabels = picker ? picker.querySelectorAll('.merqa-rev-picker-star') : [];
    const checkedStar = () => Number(picker?.querySelector('input:checked')?.value) || 5;
    const paint = (val) => {
      starLabels.forEach((s) => s.classList.toggle('is-on', Number(s.dataset.star) <= val));
      if (hint) hint.textContent = ratingLabels[val - 1] || '';
    };
    if (picker) {
      picker.addEventListener('change', () => paint(checkedStar()));
      starLabels.forEach((s) => s.addEventListener('pointerenter', () => paint(Number(s.dataset.star))));
      picker.addEventListener('pointerleave', () => paint(checkedStar()));
      paint(checkedStar());
    }

    const setNotice = (msg, isError = false) => {
      if (!writeNotice) return;
      writeNotice.textContent = msg;
      writeNotice.hidden = !msg;
      writeNotice.classList.toggle('is-error', Boolean(msg) && isError);
    };
    const showForm = (form) => {
      if (writeLoading) writeLoading.hidden = true;
      if (form) form.hidden = false;
    };

    // Same-origin review API. Throws an Error carrying status/code on failure.
    const call = async (action, body) => {
      const res = await fetch(`/api/storefront/v1/reviews${action}`, {
        method: 'POST',
        credentials: 'same-origin',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify(body),
      });
      const json = await res.json().catch(() => ({}));
      if (!res.ok) {
        const err = new Error(json?.error?.message || json?.detail || labels.labelError || 'Something went wrong. Try again.');
        err.status = res.status;
        err.code = json?.error?.code || '';
        throw err;
      }
      return json.data;
    };
    const previewOnly = (err) => err && err.status === 403 && err.code === 'preview_read_only';
    const newKey = () => (crypto.randomUUID ? crypto.randomUUID() : `${Date.now()}-${Math.random()}`);

    // Identity of the purchase being reviewed, from /context.
    let purchase = null; // { order_number, item }
    let attachments = []; // { id, name, mime_type, url, preview, uploading }
    let saveKey = newKey();
    let uploading = 0;

    const uploads = root.querySelector('[data-merqa-rev-uploads]');
    const addTile = uploads?.querySelector('.merqa-rev-upload-add');
    const fileInput = root.querySelector('[data-merqa-rev-file]');
    const submitBtn = submitForm?.querySelector('[data-merqa-rev-submit-btn]');
    const textEl = submitForm?.querySelector('textarea[name="text"]');
    const isVideo = (mime) => String(mime || '').startsWith('video/');
    const counts = () => ({
      photos: attachments.filter((a) => !isVideo(a.mime_type)).length,
      videos: attachments.filter((a) => isVideo(a.mime_type)).length,
    });
    // The order as the shopper sees it (its order number); the internal order id never reaches the browser.
    const identity = () => ({ order_number: purchase?.order_number || '', product_id: productId });

    const releasePreviews = () => attachments.forEach((a) => { if (a.preview?.startsWith('blob:')) URL.revokeObjectURL(a.preview); });

    const renderUploads = () => {
      if (!uploads) return;
      uploads.querySelectorAll('.merqa-rev-upload').forEach((n) => n.remove());
      for (const a of attachments) {
        const li = el('li', 'merqa-rev-upload');
        if (a.uploading) li.setAttribute('aria-busy', 'true');
        const src = a.preview || safeMediaURL(a.url);
        if (src) {
          const media = isVideo(a.mime_type) ? el('video') : el('img');
          media.src = src;
          if (media.tagName === 'IMG') media.alt = a.name || '';
          else { media.muted = true; media.playsInline = true; media.preload = 'metadata'; }
          li.append(media);
        } else {
          li.append(el('span', 'merqa-rev-upload-name', a.name || ''));
        }
        if (isVideo(a.mime_type)) li.append(el('span', 'merqa-rev-upload-badge', 'VIDEO'));
        if (a.uploading) {
          li.append(el('span', 'merqa-rev-upload-status', labels.labelUploading || 'Uploading…'));
        } else {
          const remove = el('button', 'merqa-rev-upload-remove');
          remove.type = 'button';
          remove.setAttribute('aria-label', `${labels.labelRemoveMedia || 'Remove'}: ${a.name || ''}`);
          remove.innerHTML = CLOSE_SVG; // constant markup
          remove.addEventListener('click', () => {
            if (a.preview?.startsWith('blob:')) URL.revokeObjectURL(a.preview);
            attachments = attachments.filter((x) => x !== a);
            saveKey = newKey();
            renderUploads();
          });
          li.append(remove);
        }
        uploads.insertBefore(li, addTile);
      }
      const c = counts();
      if (addTile) addTile.hidden = c.photos >= 5 && c.videos >= 1;
      if (submitBtn) submitBtn.disabled = uploading > 0;
    };

    const base64 = (file) => new Promise((resolve, reject) => {
      const reader = new FileReader();
      reader.onerror = () => reject(new Error(labels.labelError || 'Could not read the file.'));
      reader.onload = () => resolve(String(reader.result).split(',')[1] || '');
      reader.readAsDataURL(file);
    });

    const PHOTO_TYPES = ['image/jpeg', 'image/png', 'image/webp'];
    const VIDEO_TYPES = ['video/mp4', 'video/webm'];
    if (fileInput) {
      fileInput.addEventListener('change', async () => {
        const files = Array.from(fileInput.files || []);
        fileInput.value = '';
        setNotice('');
        for (const file of files) {
          const video = VIDEO_TYPES.includes(file.type);
          if (!(video || PHOTO_TYPES.includes(file.type)) || file.size > (video ? 20 : 5) * 1024 * 1024) {
            setNotice(labels.labelMediaType || 'Choose a supported photo or video within the size limit.', true);
            continue;
          }
          const c = counts();
          if (video ? c.videos >= 1 : c.photos >= 5) {
            setNotice(labels.labelMediaLimit || 'You can add up to 5 photos and 1 video.', true);
            continue;
          }
          const entry = { id: 0, name: file.name, mime_type: file.type, preview: URL.createObjectURL(file), uploading: true };
          attachments.push(entry);
          uploading++;
          renderUploads();
          try {
            const media = await call('/upload', { ...identity(), name: file.name, mime_type: file.type, bytes: await base64(file), idempotency_key: newKey() });
            Object.assign(entry, { id: media.id, url: media.url, uploading: false });
            saveKey = newKey();
          } catch (err) {
            URL.revokeObjectURL(entry.preview);
            attachments = attachments.filter((x) => x !== entry);
            setNotice(previewOnly(err) ? labels.labelPreviewRo : err.message, true);
          } finally {
            uploading--;
            renderUploads();
          }
        }
      });
    }

    // Existing private attachments (pending moderation) have no public URL; fetch a preview for the owner.
    const loadPrivatePreviews = async () => {
      for (const a of attachments) {
        if (a.url || a.preview) continue;
        try {
          const data = await call('/media', { ...identity(), id: a.id });
          const bytes = Uint8Array.from(atob(data.bytes), (ch) => ch.charCodeAt(0));
          a.preview = URL.createObjectURL(new Blob([bytes], { type: data.mime_type }));
          renderUploads();
        } catch {
          // The tile keeps the file name; the shopper can still remove it.
        }
      }
    };

    const prepareForm = (item) => {
      releasePreviews();
      submitForm?.reset();
      const review = item?.review || null;
      attachments = (review?.media || []).map((m) => ({ ...m }));
      saveKey = newKey();
      const rating = review?.rating || 5;
      const radio = picker?.querySelector(`input[value="${rating}"]`);
      if (radio) radio.checked = true;
      paint(checkedStar());
      if (textEl) textEl.value = review?.text || '';
      renderUploads();
      if (review && ['spam', 'trash'].includes(review.status)) {
        setNotice(labels.labelRemoved || "This review was removed and can't be edited.", true);
        submitForm?.querySelectorAll('input, textarea, button').forEach((n) => { n.disabled = true; });
        return;
      }
      submitForm?.querySelectorAll('input, textarea, button').forEach((n) => { n.disabled = false; });
      if (review) setNotice(labels.labelEditing || 'Edits go back for approval.');
      void loadPrivatePreviews();
    };

    root.querySelectorAll('[data-merqa-rev-open-write]').forEach((openBtn) => {
      if (!writeDialog) return;
      openBtn.addEventListener('click', async () => {
        setNotice('');
        if (submitForm) submitForm.hidden = true;
        if (linkForm) linkForm.hidden = true;
        if (writeLoading) writeLoading.hidden = false;
        writeDialog.showModal();
        try {
          const data = await call('/context', { product_id: productId });
          const choices = (data?.orders || []).flatMap((o) => (o.items || []).map((item) => ({ order_number: o.order_number, item })));
          purchase = choices.find((c) => Number(c.item.product_id) === productId && c.item.reviews_allowed !== false) || null;
          if (purchase) {
            prepareForm(purchase.item);
            showForm(submitForm);
          } else {
            showForm(linkForm);
          }
        } catch (err) {
          if (previewOnly(err)) {
            showForm(null);
            setNotice(labels.labelPreviewRo || 'Review submission is disabled in theme preview.');
            return;
          }
          // 401: not signed in. Guests confirm their purchase by email link.
          showForm(linkForm);
        }
      });
    });

    if (submitForm) {
      submitForm.addEventListener('input', (ev) => { if (ev.target !== fileInput) saveKey = newKey(); });
      submitForm.addEventListener('submit', async (ev) => {
        ev.preventDefault();
        const text = textEl ? textEl.value.trim() : '';
        if (!text || uploading > 0 || !purchase) return;
        if (submitBtn) { submitBtn.disabled = true; submitBtn.setAttribute('aria-busy', 'true'); }
        setNotice('');
        try {
          const review = await call('/submit', {
            ...identity(),
            rating: checkedStar(),
            text,
            media_ids: attachments.filter((a) => a.id).map((a) => a.id),
            expected_version: purchase.item.review?.version || '',
            idempotency_key: saveKey,
          });
          purchase.item.review = review;
          saveKey = newKey();
          setNotice(review?.status === 'approved' ? labels.labelPublished || 'Thank you. Your review is published.' : labels.labelPending || 'Thank you. Your review was submitted for approval.');
          submitForm.hidden = true;
          if (review?.status === 'approved' && list) void load(1, false);
        } catch (err) {
          setNotice(previewOnly(err) ? labels.labelPreviewRo : err.message, true);
        } finally {
          if (submitBtn) { submitBtn.disabled = uploading > 0; submitBtn.removeAttribute('aria-busy'); }
        }
      });
    }

    if (writeDialog) writeDialog.addEventListener('close', () => { if (submitForm?.hidden !== false) releasePreviews(); });

    if (linkForm) {
      linkForm.addEventListener('submit', async (ev) => {
        ev.preventDefault();
        const emailEl = linkForm.querySelector('input[name="email"]');
        const orderEl = linkForm.querySelector('input[name="order"]');
        const email = emailEl ? emailEl.value.trim() : '';
        // Sent as typed (with or without # or the store's prefix): the store finds the order by number and email.
        const orderNumber = String(orderEl?.value || '').trim();
        if (!email || !orderNumber) return;
        const btn = linkForm.querySelector('button[type="submit"]');
        if (btn) { btn.disabled = true; btn.setAttribute('aria-busy', 'true'); }
        setNotice('');
        try {
          await call('/request-link', { order_number: orderNumber, email });
          setNotice(labels.labelLinkSent || "If the details match a completed order, we've emailed you a review link.");
          linkForm.reset();
        } catch (err) {
          setNotice(previewOnly(err) ? labels.labelPreviewRo : err.message, true);
        } finally {
          if (btn) { btn.disabled = false; btn.removeAttribute('aria-busy'); }
        }
      });
    }
  };

  const init = (scope) => {
    scope.querySelectorAll('[data-merqa-reviews-root]').forEach(mount);
  };
  init(document);
  document.addEventListener('merqa:content', (ev) => init(ev.detail?.root || document));
})();
