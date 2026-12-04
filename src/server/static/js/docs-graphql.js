document.addEventListener('DOMContentLoaded', function() {
    const graphiqlEl = document.getElementById('graphiql');
    if (!graphiqlEl || typeof GraphiQL === 'undefined') return;
    const fetcher = GraphiQL.createFetcher({ url: graphiqlEl.getAttribute('data-endpoint-url') });
    const defaultQuery = '# ' + translate('graphql.editor_welcome') + '\n# ' + translate('graphql.editor_run_hint') + '\n\n' +
        'query GetAirport {\n  airport(ident: "KJFK") {\n    icao\n    iata\n    name\n    city\n    country\n    coordinates { lat lon }\n  }\n}\n\n' +
        'query SearchNearby {\n  nearby(lat: 40.6398, lon: -73.7781, radius: 50) {\n    icao\n    name\n    distance\n  }\n}\n';
    ReactDOM.createRoot(graphiqlEl)
        .render(React.createElement(GraphiQL, { fetcher: fetcher, defaultQuery: defaultQuery }));
    const labelEditors = function() {
        const editors = graphiqlEl.querySelectorAll('.CodeMirror textarea');
        editors.forEach(function(editor, index) {
            const suffix = editors.length > 1 ? ' ' + String(index + 1) : '';
            const label = graphiqlEl.dataset.editorLabel + suffix;
            editor.setAttribute('aria-hidden', 'true');
            editor.tabIndex = -1;
            const editorSurface = editor.closest('.CodeMirror');
            if (editorSurface) {
                editorSurface.setAttribute('role', 'textbox');
                editorSurface.setAttribute('aria-label', label);
                editorSurface.setAttribute('aria-multiline', 'true');
            }
        });
    };
    const normalizeInactivePanels = function() {
        graphiqlEl.querySelectorAll('[style*="-1000px"], [data-inactive-layout-panel]').forEach(function(panel) {
            if (panel.style.left === '-1000px') {
                panel.setAttribute('data-inactive-layout-panel', '');
                panel.style.display = 'none';
            } else if (panel.hasAttribute('data-inactive-layout-panel')) {
                panel.style.display = 'flex';
                panel.removeAttribute('data-inactive-layout-panel');
            }
        });
    };
    const editorObserver = new MutationObserver(labelEditors);
    editorObserver.observe(graphiqlEl, { childList: true, subtree: true });
    const panelObserver = new MutationObserver(normalizeInactivePanels);
    panelObserver.observe(graphiqlEl, { childList: true, subtree: true, attributes: true, attributeFilter: ['style'] });
    labelEditors();
    normalizeInactivePanels();
});
