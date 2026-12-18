(() => {
const homeSearch = document.querySelector('[data-js-home-search]');
const quickResults = document.getElementById('quick-results');

if (homeSearch && quickResults) {
    let searchTimer;

    homeSearch.addEventListener('input', function() {
        window.clearTimeout(searchTimer);
        const query = homeSearch.value.trim();
        quickResults.replaceChildren();
        if (query.length < 2) return;

        searchTimer = window.setTimeout(function() {
            const apiBase = document.documentElement.dataset.apiBase;
            fetch(apiBase + '/airports/search?q=' + encodeURIComponent(query) + '&limit=5')
                .then(function(response) {
                    if (!response.ok) throw new Error('Airport search failed');
                    return response.json();
                })
                .then(function(payload) {
                    const airports = payload.data && Array.isArray(payload.data) ? payload.data : [];
                    if (airports.length === 0) {
                        const empty = document.createElement('div');
                        empty.className = 'empty-state';
                        const message = document.createElement('p');
                        message.className = 'empty-state-message';
                        message.textContent = CLIENT_TRANSLATIONS['ui.search_no_results'] || '';
                        empty.append(message);
                        quickResults.replaceChildren(empty);
                        return;
                    }
                    const links = airports.map(function(airport) {
                        const link = document.createElement('a');
                        link.className = 'quick-result-item';
                        link.href = appPath('/airports/' + encodeURIComponent(airport.icao));
                        const code = document.createElement('strong');
                        code.className = 'airport-header-title';
                        code.textContent = airport.icao + (airport.iata ? ' / ' + airport.iata : '');
                        const name = document.createElement('span');
                        name.className = 'airport-name';
                        name.textContent = airport.name || '';
                        const location = document.createElement('span');
                        location.className = 'result-location';
                        location.textContent = [airport.city, airport.country].filter(Boolean).join(', ');
                        link.append(code, name, location);
                        return link;
                    });
                    quickResults.replaceChildren(...links);
                })
                .catch(function() {
                    const error = document.createElement('p');
                    error.className = 'alert alert-error';
                    error.setAttribute('role', 'status');
                    error.textContent = CLIENT_TRANSLATIONS['ui.api_request_failed'] || '';
                    quickResults.replaceChildren(error);
                });
        }, 300);
    });
}
})();
