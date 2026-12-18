// UI Helper Functions
const API_BASE = document.documentElement.getAttribute('data-api-base');
const BASE_URL = document.documentElement.getAttribute('data-base-url') || '';
const CLIENT_TRANSLATIONS = JSON.parse(document.documentElement.getAttribute('data-client-translations') || '{}');

function setBusy(form, busy) {
    Array.from(form.elements).filter((button) => button.type === 'submit').forEach((button) => {
        if (busy) {
            button.style.setProperty('--btn-hold-width', `${button.offsetWidth}px`);
            button.setAttribute('aria-busy', 'true');
            button.setAttribute('aria-disabled', 'true');
        } else {
            button.removeAttribute('aria-busy');
            button.removeAttribute('aria-disabled');
            button.style.removeProperty('--btn-hold-width');
        }
    });
    if (busy) form.dataset.submitting = 'true';
    else delete form.dataset.submitting;
}

document.addEventListener('submit', (event) => {
    const form = event.target;
    if (form.method === 'dialog') return;
    if (form.dataset.confirming) {
        delete form.dataset.confirming;
        setBusy(form, true);
        return;
    }
    if (event.submitter?.hasAttribute('data-confirm-dialog')) return;
    if (form.dataset.submitting) {
        event.preventDefault();
        return;
    }
    setBusy(form, true);
}, true);

document.addEventListener('close', (event) => {
    event.target.querySelectorAll('form[data-submitting]').forEach((form) => setBusy(form, false));
}, true);

window.addEventListener('pageshow', (event) => {
    if (event.persisted) document.querySelectorAll('form[data-submitting]').forEach((form) => setBusy(form, false));
});

document.querySelectorAll('.theme-toggle-form').forEach((form) => {
    form.addEventListener('submit', async (event) => {
        if (event.submitter?.hasAttribute('data-confirm-dialog') && !form.dataset.confirmedSubmit) {
            event.preventDefault();
            return;
        }
        delete form.dataset.confirmedSubmit;
        const theme = form.elements.theme?.value;
        if (!['dark', 'light', 'auto'].includes(theme) || !API_BASE) return;

        event.preventDefault();
        const body = new URLSearchParams();
        for (const [name, value] of new FormData(form)) body.append(name, value);
        try {
            const response = await window.fetch(`${API_BASE}/server/preferences`, {
                method: 'POST',
                credentials: 'same-origin',
                headers: {'Accept': 'application/json', 'Content-Type': 'application/x-www-form-urlencoded'},
                body
            });
            if (!response.ok) throw new Error(`Theme preference save failed: ${response.status}`);
            setBusy(form, false);
            document.documentElement.classList.remove('theme-dark', 'theme-light', 'theme-auto');
            document.documentElement.classList.add(`theme-${theme}`);
            form.querySelectorAll('svg[data-theme-value]').forEach((icon) => {
                icon.toggleAttribute('hidden', icon.dataset.themeValue !== theme);
            });
            const label = translate('theme.switch_current').replace('{theme}', translate(`theme.${theme}`));
            form.querySelector('button[type="submit"]')?.setAttribute('aria-label', label);
            form.elements.theme.value = ({dark: 'light', light: 'auto', auto: 'dark'})[theme];
        } catch (error) {
            console.error(error);
            HTMLFormElement.prototype.submit.call(form);
        } finally {
            setBusy(form, false);
        }
    });
});

function translate(key) {
    return CLIENT_TRANSLATIONS[key] || key;
}

function appPath(path) {
    return BASE_URL + path;
}

let hasDirtyForm = false;
let buildReloadScheduled = false;
let serviceWorkerUpdateAccepted = false;
let serviceWorkerReloading = false;
const bootRecoveryKey = 'airports_recovered';
const buildRecoveryKey = 'airports_build_recovered';
let bootRecoveryTimer = setTimeout(function() {
    let recovered = false;
    try { recovered = sessionStorage.getItem(bootRecoveryKey) === '1'; } catch (_) { recovered = false; }
    if (recovered) {
        showBootRecoveryError();
        return;
    }
    try { sessionStorage.setItem(bootRecoveryKey, '1'); } catch (_) {}
    const clearSite = Promise.all([
        navigator.serviceWorker ? navigator.serviceWorker.getRegistrations().then(function(registrations) {
            return Promise.all(registrations.map(function(registration) { return registration.unregister(); }));
        }) : Promise.resolve(),
        window.caches ? caches.keys().then(function(keys) { return Promise.all(keys.map(function(key) { return caches.delete(key); })); }) : Promise.resolve()
    ]);
    let reloadStarted = false;
    const reload = function() {
        if (reloadStarted) return;
        reloadStarted = true;
        window.location.reload();
    };
    clearSite.catch(function() {}).finally(reload);
    setTimeout(reload, 2000);
}, 10000);
if (document.readyState === 'loading') {
    document.addEventListener('DOMContentLoaded', function() { clearTimeout(bootRecoveryTimer); }, {once: true});
} else {
    clearTimeout(bootRecoveryTimer);
}
document.addEventListener('input', function(event) {
    if (event.target && event.target.closest('form')) hasDirtyForm = true;
}, true);
document.addEventListener('change', function(event) {
    if (event.target && event.target.closest('form')) hasDirtyForm = true;
}, true);

function metaText(name, fallback) {
    const element = document.querySelector('meta[name="' + name + '"]');
    return element && element.content ? element.content : fallback;
}

function showBootRecoveryError() {
    const defaults = {
        title: 'Offline',
        heading: 'Unable to load the application',
        message: 'The application could not start. Check your connection and try again.'
    };
    const strings = window.caches
        ? caches.open('airports-offline-strings').then(function(cache) {
            return cache.match('/offline-strings.json').then(function(response) {
                return response ? response.json() : defaults;
            });
        }).catch(function() { return defaults; })
        : Promise.resolve(defaults);
    strings.then(function(value) {
        const panel = document.createElement('main');
        panel.className = 'container container-sm empty-state section-card';
        panel.setAttribute('role', 'alert');
        const headingElement = document.createElement('h1');
        headingElement.className = 'empty-state-title';
        headingElement.textContent = value.heading || defaults.heading;
        const messageElement = document.createElement('p');
        messageElement.className = 'empty-state-message';
        messageElement.textContent = value.message || defaults.message;
        const reload = document.createElement('a');
        reload.className = 'btn btn-primary';
        reload.href = window.location.href;
        reload.textContent = value.reload || 'Reload';
        panel.append(headingElement, messageElement, reload);
        document.title = value.title || defaults.title;
        document.body.replaceChildren(panel);
    });
}

function showConnectionBanner() {
    let banner = document.getElementById('connection-status-banner');
    if (banner) return;
    banner = document.createElement('div');
    banner.id = 'connection-status-banner';
    banner.className = 'status-banner status-warning';
    banner.setAttribute('role', 'status');
    banner.setAttribute('aria-live', 'polite');
    banner.textContent = metaText('connection-reconnecting', 'Reconnecting to the server…');
    document.body.appendChild(banner);
}

function clearConnectionBanner() {
    document.getElementById('connection-status-banner')?.remove();
}

window.addEventListener('offline', function() {
    let banner = document.getElementById('connection-status-banner');
    if (!banner) {
        banner = document.createElement('div');
        banner.id = 'connection-status-banner';
        banner.className = 'status-banner status-warning';
        banner.setAttribute('role', 'status');
        banner.setAttribute('aria-live', 'polite');
        document.body.appendChild(banner);
    }
    banner.textContent = metaText('offline-indicator', 'You are offline. Some features may be unavailable.');
});
window.addEventListener('online', clearConnectionBanner);

function showUpdateNotification() {
    if (document.getElementById('app-update-banner')) return;
    const banner = document.createElement('div');
    banner.id = 'app-update-banner';
    banner.className = 'status-banner status-warning';
    banner.setAttribute('role', 'status');
    const label = document.createElement('span');
    label.textContent = metaText('app-update-available', 'A new version is available');
    const actions = document.createElement('div');
    actions.className = 'cluster';
    const update = document.createElement('button');
    update.type = 'button';
    update.className = 'btn btn-primary';
    update.textContent = metaText('app-update-now', 'Update Now');
    update.addEventListener('click', function() {
        serviceWorkerUpdateAccepted = true;
        applyServiceWorkerUpdate();
    });
    const later = document.createElement('button');
    later.type = 'button';
    later.className = 'btn btn-secondary';
    later.textContent = metaText('app-update-later', 'Later');
    later.addEventListener('click', function() { banner.remove(); });
    actions.append(update, later);
    banner.append(label, actions);
    document.body.appendChild(banner);
}

function reloadOnce() {
    if (serviceWorkerReloading) return;
    serviceWorkerReloading = true;
    window.location.reload();
}

function applyServiceWorkerUpdate() {
    navigator.serviceWorker.ready.then(function(registration) {
        if (registration.waiting) {
            registration.waiting.postMessage({type: 'SKIP_WAITING'});
            setTimeout(reloadOnce, 5000);
        } else {
            reloadOnce();
        }
    }).catch(reloadOnce);
}

function handleBuildStamp(response) {
    const nextStamp = response.headers.get('X-Build');
    const pageStamp = document.documentElement.dataset.buildStamp;
    if (!nextStamp || !pageStamp || nextStamp === pageStamp || buildReloadScheduled) return;
    if (hasDirtyForm) {
        showUpdateNotification();
        return;
    }
    let recovered = false;
    try { recovered = sessionStorage.getItem(buildRecoveryKey) === nextStamp; } catch (_) {}
    if (recovered) return;
    buildReloadScheduled = true;
    try { sessionStorage.setItem(buildRecoveryKey, nextStamp); } catch (_) {}
    setTimeout(function() { window.location.reload(); }, 250);
}

const nativeFetch = window.fetch.bind(window);
window.fetch = async function(input, init) {
    init = init || {};
    const method = String(init.method || (input instanceof Request ? input.method : 'GET')).toUpperCase();
    const safeToRetry = method === 'GET' || method === 'HEAD';
    for (let attempt = 0; ; attempt++) {
        const controller = new AbortController();
        const timeout = setTimeout(function() { controller.abort(); }, 30000);
        const parentSignal = init.signal || (input instanceof Request ? input.signal : null);
        const abortParent = function() { controller.abort(); };
        if (parentSignal) {
            if (parentSignal.aborted) controller.abort();
            else parentSignal.addEventListener('abort', abortParent, {once: true});
        }
        let response;
        try {
            response = await nativeFetch(input, Object.assign({}, init, {signal: controller.signal}));
        } catch (error) {
            showConnectionBanner();
            throw error;
        } finally {
            clearTimeout(timeout);
            if (parentSignal) parentSignal.removeEventListener('abort', abortParent);
        }
        if (response.status === 503) {
            showConnectionBanner();
            if (safeToRetry && attempt < 5) {
                const retryAfter = response.headers.get('Retry-After');
                const seconds = Number(retryAfter);
                const dateDelay = Number.isFinite(seconds) ? seconds * 1000 : Math.max(0, Date.parse(retryAfter || '') - Date.now());
                const backoff = Math.min(30000, 1000 * Math.pow(2, attempt));
                const delay = Math.min(30000, dateDelay || backoff) + Math.floor(Math.random() * 250);
                await new Promise(function(resolve) { setTimeout(resolve, delay); });
                continue;
            }
        } else if (response.ok) {
            clearConnectionBanner();
        }
        handleBuildStamp(response);
        return response;
    }
};

function toggleMobileMenu() {
    const checkbox = document.getElementById('nav-toggle');
    if (checkbox) checkbox.checked = !checkbox.checked;
}

function initNavigation() {
    const checkbox = document.getElementById('nav-toggle');
    const panel = document.getElementById('nav-panel');
    const toggle = document.querySelector('.nav-toggle');
    const desktopNav = document.getElementById('main-navigation');
    if (!checkbox || !panel || !toggle || !desktopNav) return;

    function updateMenuState(focusPanel) {
        const open = checkbox.checked;
        panel.inert = !open;
        toggle.setAttribute('aria-expanded', String(open));
        if (focusPanel && open) panel.querySelector('a')?.focus();
    }

    function updateResponsiveMenu() {
        const collapsed = window.innerWidth >= 768 && desktopNav.scrollWidth > desktopNav.clientWidth;
        document.documentElement.classList.toggle('nav-collapsed', collapsed);
        if (!collapsed && window.innerWidth >= 768) checkbox.checked = false;
        updateMenuState(false);
    }

    panel.inert = true;
    toggle.setAttribute('aria-expanded', 'false');
    checkbox.addEventListener('change', function() { updateMenuState(true); });
    window.addEventListener('resize', updateResponsiveMenu);
    document.addEventListener('keydown', function(event) {
        if (!checkbox.checked) return;
        if (event.key === 'Escape') {
            checkbox.checked = false;
            updateMenuState(false);
            toggle.focus();
            return;
        }
        if (event.key !== 'Tab') return;
        const focusable = Array.from(panel.querySelectorAll('a[href], button:not([disabled]), [tabindex="0"]'));
        if (focusable.length === 0) return;
        const first = focusable[0];
        const last = focusable[focusable.length - 1];
        if (event.shiftKey && document.activeElement === first) {
            event.preventDefault();
            last.focus();
        } else if (!event.shiftKey && document.activeElement === last) {
            event.preventDefault();
            first.focus();
        }
    });
    updateResponsiveMenu();
}

initNavigation();

// Toast durations come from the server-rendered toast region; errors never auto-dismiss.
const toastData = document.getElementById('toast-container')?.dataset ?? {};
const toastSeconds = (value, fallback) => {
    const parsed = Number.parseFloat(value);
    return Number.isFinite(parsed) && parsed >= 0 ? parsed : fallback;
};
const TOAST_DURATIONS = {
    success: toastSeconds(toastData.toastDuration, 3) * 1000,
    info: toastSeconds(toastData.toastDuration, 3) * 1000,
    warning: toastSeconds(toastData.toastWarningDuration, 5) * 1000,
    error: 0
};
const TOAST_ICONS = { success: '✓', error: '✗', warning: '⚠', info: 'ℹ' };
const TOAST_MAX_VISIBLE = 5;

function showToast(message, type) {
    type = type || 'info';
    const container = document.getElementById('toast-container');
    const toast = document.createElement('div');
    toast.className = 'toast toast-' + type;
    toast.setAttribute('role', 'alert');
    toast.setAttribute('aria-live', 'polite');

    const icon = document.createElement('span');
    icon.className = 'toast-icon';
    icon.textContent = TOAST_ICONS[type] || TOAST_ICONS.info;

    const msg = document.createElement('span');
    msg.className = 'toast-message';
    msg.textContent = message;

    const close = document.createElement('button');
    close.className = 'toast-close';
    close.setAttribute('aria-label', translate('ui.toast_dismiss'));
    close.textContent = '×';

    toast.append(icon, msg, close);

    function dismiss() {
        const isRtl = document.documentElement.getAttribute('dir') === 'rtl';
        toast.style.animation = (isRtl ? 'slideOutRTL' : 'slideOut') + ' 0.3s ease forwards';
        setTimeout(function() { toast.remove(); }, 300);
    }

    // Click anywhere on the toast (or the X) dismisses it early.
    toast.addEventListener('click', dismiss);

    const duration = TOAST_DURATIONS[type] ?? TOAST_DURATIONS.info;
    let remaining = duration;
    let timerId = null;
    let startedAt = 0;
    let progress = null;

    function startTimer() {
        startedAt = Date.now();
        timerId = setTimeout(dismiss, remaining);
    }

    function pauseTimer() {
        if (timerId === null) {
            return;
        }
        clearTimeout(timerId);
        timerId = null;
        remaining -= Date.now() - startedAt;
    }

    // duration 0 = no auto-dismiss (errors stay until clicked).
    if (duration > 0) {
        progress = document.createElement('div');
        progress.className = 'toast-progress';
        toast.appendChild(progress);

        toast.addEventListener('mouseenter', pauseTimer);
        toast.addEventListener('mouseleave', startTimer);
        startTimer();
    }

    // Newest on top per the stacking spec; cap at max visible toasts.
    container.prepend(toast);
    while (container.children.length > TOAST_MAX_VISIBLE) {
        container.lastElementChild.remove();
    }
}

document.addEventListener('DOMContentLoaded', function() {
    document.querySelectorAll('input[data-indeterminate="true"]').forEach(function(input) {
        input.indeterminate = true;
    });

    const notice = document.getElementById('owner-token-notice');
    if (!notice) return;
    showToast(notice.textContent.trim(), 'success');
    notice.hidden = true;
});

document.addEventListener('DOMContentLoaded', function() {
    document.querySelectorAll('[data-js-copy]').forEach(function(button) {
        button.addEventListener('click', function() { copyValue(button); });
    });
});

document.addEventListener('DOMContentLoaded', function() {
    const trigger = document.querySelector('[data-js-gallery-modal-open]');
    const dialog = document.querySelector('dialog[aria-labelledby="gallery-modal-title"]');
    if (!trigger || !dialog || typeof dialog.showModal !== 'function') return;

    trigger.addEventListener('click', function() { dialog.showModal(); });
    dialog.addEventListener('click', function(event) {
        if (event.target === dialog) dialog.close();
    });
});

document.addEventListener('DOMContentLoaded', function() {
    const dialog = document.getElementById('confirm-modal');
    const message = document.getElementById('confirm-modal-message');
    const confirmButton = document.getElementById('confirm-modal-submit');
    if (!dialog || !message || !confirmButton || typeof dialog.showModal !== 'function') return;

    let pendingForm;
    let pendingSubmitter;
    let allowSubmit = false;
    document.querySelectorAll('form').forEach(function(form) {
        form.addEventListener('submit', function(event) {
            if (allowSubmit) {
                allowSubmit = false;
                return;
            }
            const submitter = event.submitter;
            if (!submitter || !submitter.hasAttribute('data-confirm-dialog')) return;
            event.preventDefault();
            pendingForm = form;
            pendingSubmitter = submitter;
            message.textContent = submitter.dataset.confirmMessage || '';
            confirmButton.textContent = submitter.dataset.confirmLabel || translate('common.confirm');
            dialog.showModal();
        });
    });
    confirmButton.addEventListener('click', function() {
        if (!pendingForm) return;
        const form = pendingForm;
        const submitter = pendingSubmitter;
        if (!form.reportValidity()) return;
        pendingForm = undefined;
        pendingSubmitter = undefined;
        dialog.close();
        allowSubmit = true;
        form.dataset.confirming = 'true';
        form.dataset.confirmedSubmit = 'true';
        try {
            form.requestSubmit(submitter);
        } finally {
            delete form.dataset.confirming;
        }
    });
});

// ── Site banner ──────────────────────────────────────────────────────────────
// The dismiss form works as a plain POST without JavaScript. The server owns
// the dismissed-announcements cookie; this enhancement sends the same form.
function dismissAnnouncement(form) {
    const banner = form.closest('.site-banner');
    if (!banner) return;
    const body = new URLSearchParams(new FormData(form));
    fetch(form.action, {
        method: form.method || 'POST',
        credentials: 'same-origin',
        headers: {'Accept': 'text/html', 'Content-Type': 'application/x-www-form-urlencoded'},
        body
    }).then(function(response) {
        if (!response.ok) throw new Error('Announcement dismissal failed');
        banner.remove();
    }).catch(function() {
        setBusy(form, false);
        showToast(translate('ui.api_request_failed'), 'error');
    });
}

// Service worker registration
if ('caches' in window) {
    const metaValue = function(name) {
        const element = document.querySelector('meta[name="' + name + '"]');
        return element ? element.content : '';
    };
    const offlineStrings = {
        lang: document.documentElement.lang || 'en',
        dir: document.documentElement.dir || 'ltr',
        title: metaValue('offline-title'),
        heading: metaValue('offline-heading'),
        message: metaValue('offline-message'),
        unavailable_title: metaValue('offline-unavailable-title'),
        unavailable_heading: metaValue('offline-unavailable-heading'),
        unavailable_message: metaValue('offline-unavailable-message'),
        reload: metaValue('offline-reload')
    };
    caches.open('airports-offline-strings').then(function(cache) {
        return cache.put('/offline-strings.json', new Response(JSON.stringify(offlineStrings), {
            headers: {'Content-Type': 'application/json'}
        }));
    }).catch(function() {});
}

if ('serviceWorker' in navigator) {
    const offlineVariant = document.querySelector('meta[name="offline-variant"]');
    const postOfflineVariant = function(worker) {
        const variant = offlineVariant ? offlineVariant.content : '';
        if (navigator.onLine !== false && worker && /^[A-Za-z0-9_-]+\.[A-Za-z0-9_-]+\.[A-Za-z0-9_-]+$/.test(variant)) {
            worker.postMessage({type: 'OFFLINE_VARIANT', variant: variant});
        }
    };
    navigator.serviceWorker.addEventListener('controllerchange', function() {
        postOfflineVariant(navigator.serviceWorker.controller);
        if (serviceWorkerUpdateAccepted) reloadOnce();
    });
    window.addEventListener('load', function() {
        navigator.serviceWorker.register(appPath('/sw.js')).then(function(registration) {
            postOfflineVariant(navigator.serviceWorker.controller || registration.active);
            navigator.serviceWorker.ready.then(function(readyRegistration) {
                postOfflineVariant(navigator.serviceWorker.controller || readyRegistration.active);
            }).catch(function() {});
            setInterval(function() { registration.update().catch(function() {}); }, 60 * 60 * 1000);
            registration.addEventListener('updatefound', function() {
                const worker = registration.installing;
                if (!worker) return;
                worker.addEventListener('statechange', function() {
                    if (worker.state === 'installed' && navigator.serviceWorker.controller) showUpdateNotification();
                });
            });
            if (registration.waiting && navigator.serviceWorker.controller) showUpdateNotification();
        }).catch(function() {});
    });
}

let deferredInstallPrompt;
const installButton = document.querySelector('[data-install-action]');
const isStandaloneInstall = window.matchMedia('(display-mode: standalone)').matches || window.navigator.standalone === true;
if (installButton) {
    window.addEventListener('beforeinstallprompt', function(event) {
        if (isStandaloneInstall) return;
        event.preventDefault();
        deferredInstallPrompt = event;
        installButton.hidden = false;
    });
    installButton.addEventListener('click', function() {
        if (!deferredInstallPrompt) return;
        deferredInstallPrompt.prompt();
        deferredInstallPrompt.userChoice.then(function() {
            deferredInstallPrompt = null;
            installButton.hidden = true;
        }).catch(function() {
            deferredInstallPrompt = null;
            installButton.hidden = true;
        });
    });
window.addEventListener('appinstalled', function() {
    deferredInstallPrompt = null;
    if (installButton) installButton.hidden = true;
});
}

// copyValue copies the element's data-copy attribute to the clipboard and
// swaps the trigger button's label to a translated "Copied!" state for
// visual feedback, using the active locale if the template omits its label.
function copyValue(target) {
    const selector = target.getAttribute('data-copy-selector');
    const source = selector === 'previous'
        ? target.previousElementSibling?.matches('.copy-value') ? target.previousElementSibling : null
        : selector ? document.querySelector(selector) : null;
    const value = target.getAttribute('data-copy') || (source ? source.textContent : '');
    if (!value) return;
    navigator.clipboard.writeText(value).then(function() {
        const copiedText = target.getAttribute('data-copied-label') || translate('common.copied');
        const original = target.textContent;
        target.textContent = '✓ ' + copiedText;
        target.setAttribute('aria-live', 'polite');
        target.classList.add('copied');
        setTimeout(function() {
            target.textContent = original;
            target.classList.remove('copied');
        }, 2000);
    });
}

// ── GeoIP page ────────────────────────────────────────────────────────────────
// ── Centralized event delegation ────────────────────────────────────────────
// CSP script-src 'self' forbids inline event handler attributes, so every
// interactive element is bound via a single data-js-action attribute and
// dispatched here instead of scattering per-element listeners.
function dispatchAction(action, target) {
    switch (action) {
        case 'toggle-mobile-menu':
            toggleMobileMenu();
            break;
        case 'navigate':
            const href = target.getAttribute('data-href');
            if (href) window.location = href;
            break;
        case 'cookie-preferences':
            showCookiePreferences();
            break;
        default:
            break;
    }
}

function showCookiePreferences() {
    const dialog = document.getElementById('cookie-preferences-modal');
    if (dialog && typeof dialog.showModal === 'function') dialog.showModal();
}

document.addEventListener('click', function(e) {
    const actionTarget = e.target.closest('[data-js-action]');
    if (actionTarget) {
        if (actionTarget.tagName === 'A' && ['detect-location', 'cookie-preferences'].includes(actionTarget.getAttribute('data-js-action')) && document.getElementById('cookie-preferences-modal')) e.preventDefault();
        dispatchAction(actionTarget.getAttribute('data-js-action'), actionTarget);
    }

    // Close mobile menu when clicking outside it.
    const nav = document.getElementById('main-nav');
    const toggle = document.querySelector('.mobile-menu-toggle');
    if (nav && toggle && !nav.contains(e.target) && !toggle.contains(e.target)) {
        nav.classList.remove('active');
    }
});

document.addEventListener('change', function(e) {
    const target = e.target.closest('[data-js-action]');
    if (!target) return;
    if (target.getAttribute('data-js-action') === 'submit-lang-form') {
        target.form.submit();
    }
});

document.addEventListener('submit', function(e) {
    const target = e.target.closest('[data-js-action]');
    if (!target) return;
    const action = target.getAttribute('data-js-action');
    // Every form below works as a plain GET without JavaScript (AI.md
    // PART 16 "No JavaScript-Disabled Broken State"). When JS is available,
    // preventDefault() takes over the submission via AJAX/client-side
    // navigation so there is no double-submission.
    if (action === 'dismiss-announcement') {
        e.preventDefault();
        dismissAnnouncement(target);
    }
});
