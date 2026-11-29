document.addEventListener('DOMContentLoaded', function() {
    const swaggerEl = document.getElementById('swagger-ui');
    if (!swaggerEl || typeof SwaggerUIBundle === 'undefined') return;
    window.ui = SwaggerUIBundle({
        url: swaggerEl.getAttribute('data-spec-url'),
        dom_id: '#swagger-ui',
        deepLinking: true,
        presets: [
            SwaggerUIBundle.presets.apis,
            SwaggerUIStandalonePreset
        ],
        plugins: [
            SwaggerUIBundle.plugins.DownloadUrl
        ],
        layout: 'StandaloneLayout'
    });
    const labelServers = function() {
        swaggerEl.querySelectorAll('.servers select:not([aria-label]):not([aria-labelledby])').forEach(function(select) {
            select.setAttribute('aria-label', swaggerEl.getAttribute('data-server-select-label'));
        });
    };
    new MutationObserver(labelServers).observe(swaggerEl, { childList: true, subtree: true });
    labelServers();
});
