(() => {
const nearbyForm = document.querySelector('[data-nearby-form]');
const locationButton = document.querySelector('[data-nearby-use-location]');

if (nearbyForm && locationButton) {
    locationButton.addEventListener('click', function() {
        if (!navigator.geolocation) {
            showToast(CLIENT_TRANSLATIONS['ui.geolocation_unsupported'] || '', 'error');
            return;
        }
        showToast(CLIENT_TRANSLATIONS['ui.geolocation_loading'] || '', 'info');
        navigator.geolocation.getCurrentPosition(function(position) {
            nearbyForm.elements.lat.value = position.coords.latitude.toFixed(4);
            nearbyForm.elements.lon.value = position.coords.longitude.toFixed(4);
            showToast(CLIENT_TRANSLATIONS['ui.geolocation_detected'] || '', 'success');
        }, function() {
            showToast(CLIENT_TRANSLATIONS['ui.geolocation_failed'] || '', 'error');
        });
    });
}
})();
