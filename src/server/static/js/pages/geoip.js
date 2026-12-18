(() => {
const geoIPForm = document.getElementById('geoip-form');

if (geoIPForm) {
    geoIPForm.addEventListener('submit', function(event) {
        event.preventDefault();
        const input = geoIPForm.elements.ip;
        const ip = input.value.trim();
        if (!ip) return;

        const apiBase = document.documentElement.dataset.apiBase;
        const result = document.getElementById('geoip-result');
        const errorBox = document.getElementById('geoip-error');
        const errorMessage = document.getElementById('error-message');
        result.hidden = true;
        errorBox.hidden = true;

        fetch(apiBase + '/geoip/' + encodeURIComponent(ip))
            .then(function(response) {
                if (!response.ok) throw new Error('GeoIP lookup failed');
                return response.json();
            })
            .then(function(payload) {
                if (payload.ok === false) throw new Error(payload.message || CLIENT_TRANSLATIONS['ui.lookup_failed']);
                const data = payload.data || payload;
                const location = document.getElementById('location-data');
                const details = document.createElement('dl');
                details.className = 'info-list';
                [
                    [CLIENT_TRANSLATIONS['geoip.ip_label'], data.ip || ip],
                    [CLIENT_TRANSLATIONS['geoip.country_label'], (data.country_name || '-') + ' (' + (data.country || '-') + ')'],
                    [CLIENT_TRANSLATIONS['geoip.city_label'], data.city || '-'],
                    [CLIENT_TRANSLATIONS['geoip.latitude_label'], data.latitude ?? '-'],
                    [CLIENT_TRANSLATIONS['geoip.longitude_label'], data.longitude ?? '-'],
                    [CLIENT_TRANSLATIONS['geoip.asn_label'], data.asn || '-'],
                    [CLIENT_TRANSLATIONS['geoip.isp_label'], data.asn_org || '-']
                ].forEach(function(entry) {
                    const term = document.createElement('dt');
                    term.textContent = String(entry[0] || '');
                    const value = document.createElement('dd');
                    value.textContent = String(entry[1]);
                    details.append(term, value);
                });
                location.replaceChildren(details);
                result.hidden = false;
                const nearby = document.getElementById('nearby-data');
                nearby.replaceChildren();
                if (Number.isFinite(Number(data.latitude)) && Number.isFinite(Number(data.longitude))) {
                    return updateNearbyAirports(apiBase, ip);
                }
            })
            .catch(function(error) {
                errorMessage.textContent = error.message || CLIENT_TRANSLATIONS['ui.request_failed'];
                errorBox.hidden = false;
            })
            .finally(function() {
                setBusy(geoIPForm, false);
            });
    });
}

function updateNearbyAirports(apiBase, ip) {
    const nearby = document.getElementById('nearby-data');
    return fetch(apiBase + '/geoip/airports/nearby?ip=' + encodeURIComponent(ip))
        .then(function(response) {
            if (!response.ok) throw new Error('Nearby airport lookup failed');
            return response.json();
        })
        .then(function(payload) {
            const data = payload.data || payload;
            const airports = Array.isArray(data.nearby_airports) ? data.nearby_airports : Array.isArray(data) ? data : [];
            if (airports.length === 0) {
                const empty = document.createElement('div');
                empty.className = 'empty-state';
                const message = document.createElement('p');
                message.className = 'empty-state-message';
                message.textContent = CLIENT_TRANSLATIONS['ui.no_airports_nearby'] || '';
                empty.append(message);
                nearby.replaceChildren(empty);
                return;
            }
            const list = document.createElement('ol');
            list.className = 'result-list';
            airports.slice(0, 10).forEach(function(airport) {
                const item = document.createElement('li');
                item.className = 'result-item';
                const link = document.createElement('a');
                link.className = 'result-title';
                link.href = appPath('/airports/' + encodeURIComponent(airport.icao || airport.iata || ''));
                link.textContent = (airport.icao || '') + (airport.iata ? ' / ' + airport.iata : '');
                const name = document.createElement('p');
                name.className = 'result-desc';
                name.textContent = airport.name || '';
                const distance = document.createElement('p');
                distance.className = 'result-meta';
                distance.textContent = airport.distance ? airport.distance + ' ' + (airport.distance_unit || '') : '';
                item.append(link, name, distance);
                list.append(item);
            });
            nearby.replaceChildren(list);
        })
        .catch(function() {
            const empty = document.createElement('div');
            empty.className = 'empty-state';
            const message = document.createElement('p');
            message.className = 'empty-state-message';
            message.textContent = CLIENT_TRANSLATIONS['ui.nearby_load_failed'] || '';
            empty.append(message);
            nearby.replaceChildren(empty);
        });
}
})();
