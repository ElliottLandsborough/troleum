let map;
let latestPins = null;
let markersById = new Map();
let infoWindowsById = new Map();
// Station ID -> the HTML its info window was last given, so an open window is
// only redrawn (closing anything expanded in it) when its content changed.
let infoContentById = new Map();
let stationSnapshotsById = new Map();
let debounceTimer = null;
let abortController = null;
let userLat = null;
let userLng = null;
let routesApiRouteClass = null;
let activeRoutePolylines = [];
// Station ID -> { miles, origin } for routes driven to that station. A
// distance is only shown while the current origin is still where it was
// measured from (see getRouteDistanceMiles).
let routeDistanceByStationId = new Map();
let userLocationInfoWindow = null;
let userEstimatedAddress = null;
let searchLocationInfoWindow = null;
let searchSetAddress = null;
let placesAutocomplete = null;
let locationInputElement = null;
let requestStationsForCurrentView = null;
let activeRouteStationId = null;
const USER_MARKER_Z_INDEX = 1000000;
const MARKER_COLOR_DEFAULT = '#4285F4';
const MARKER_COLOR_CHEAPEST = '#34A853';
const MARKER_COLOR_MEDIUM = '#FBBC05';
const MARKER_COLOR_EXPENSIVE = '#EA4335';
// A station whose price for the selected fuel may be out of date: it is not
// ranked against the others (see buildMarkerColorByPinId).
const MARKER_COLOR_STALE = '#9AA0A6';
const FUEL_TYPE_DISPLAY_ORDER = [
    'E10',
    'E5',
    'B7_STANDARD',
    'B7_PREMIUM',
    'HVO',
    'B10',
];
let isFollowingMyLocation = true;
let pendingFollowMeLocationRequest = false;
let selectedStationMarkerId = null;
const GOOGLE_MAPS_MAP_ID = '570b6285826fd5d96eb33627';
const MAP_THEME_MEDIA_QUERY = '(prefers-color-scheme: dark)';
const UK_AUTOCOMPLETE_BOUNDS = {
    north: 61.2,
    south: 49.8,
    west: -8.8,
    east: 2.1,
};
const GEOLOCATE_TIMEOUT_MS = 30000;
const GEOLOCATION_REQUEST_OPTIONS = {
    enableHighAccuracy: true,
    timeout: GEOLOCATE_TIMEOUT_MS,
    maximumAge: 120000,
};
const GEOLOCATION_CACHED_FIRST_OPTIONS = {
    enableHighAccuracy: false,
    timeout: 1500,
    maximumAge: 1800000,
};
const GEOLOCATION_FALLBACK_OPTIONS = {
    enableHighAccuracy: false,
    timeout: 2000,
    maximumAge: 900000,
};
const GEOLOCATION_WATCH_OPTIONS = {
    enableHighAccuracy: false,
    // No explicit timeout here. On some mobile browsers watchPosition can
    // repeatedly timeout and generate noisy errors even when permission is fine.
    maximumAge: 120000,
};
const INFO_PANEL_STORAGE_KEY = 'troleum_info_panel_open';
const SORT_OPTION_STORAGE_KEY = 'troleum_sort_option';
const EXCLUDE_MOTORWAY_STORAGE_KEY = 'troleum_exclude_motorway';
// A price the station has not updated for this many days is flagged as
// possibly out of date (the server's stale_price_entries_count uses the same).
const STALE_PRICE_DAYS = 30;
const MS_PER_MINUTE = 60 * 1000;
const AMENITY_LABELS = {
    adblue_pumps: 'AdBlue pumps',
    adblue_packaged: 'AdBlue (packaged)',
    lpg_pumps: 'LPG',
    car_wash: 'Car wash',
    customer_toilets: 'Toilets',
    water_filling: 'Water',
};
// Opening hours from the server are Monday first.
const DAY_NAMES = ['Monday', 'Tuesday', 'Wednesday', 'Thursday', 'Friday', 'Saturday', 'Sunday'];
const LONDON_WEEKDAYS = ['Mon', 'Tue', 'Wed', 'Thu', 'Fri', 'Sat', 'Sun'];
// Station hours are UK local time, whatever the visitor's time zone.
const londonClockFormat = new Intl.DateTimeFormat('en-GB', {
    timeZone: 'Europe/London',
    weekday: 'short',
    hour: '2-digit',
    minute: '2-digit',
    hourCycle: 'h23',
});
const londonDateTimeFormat = new Intl.DateTimeFormat('en-GB', {
    timeZone: 'Europe/London',
    dateStyle: 'medium',
    timeStyle: 'short',
});
const relativeTimeFormat = new Intl.RelativeTimeFormat('en-GB', { numeric: 'auto' });
const INFO_PANEL_MOBILE_BREAKPOINT = 900;
const SHOULD_LOG_TO_CONSOLE = window.location.hostname === '127.0.0.1';
let isInfoPanelOpen = true;
let isLocatingUser = false;
let locatingUserTimeoutId = null;

function localConsole(method, ...args) {
    if (!SHOULD_LOG_TO_CONSOLE) {
        return;
    }

    const logger = console?.[method];
    if (typeof logger === 'function') {
        logger(...args);
    }
}

const MAP_DARK_STYLE_FALLBACK = [
    { elementType: 'geometry', stylers: [{ color: '#1f2630' }] },
    { elementType: 'labels.text.fill', stylers: [{ color: '#b7c3d0' }] },
    { elementType: 'labels.text.stroke', stylers: [{ color: '#1f2630' }] },
    { featureType: 'administrative', elementType: 'geometry', stylers: [{ color: '#3d4a59' }] },
    { featureType: 'poi', elementType: 'geometry', stylers: [{ color: '#2a333f' }] },
    { featureType: 'road', elementType: 'geometry', stylers: [{ color: '#2f3a47' }] },
    { featureType: 'road.highway', elementType: 'geometry', stylers: [{ color: '#3b4b5c' }] },
    { featureType: 'transit', elementType: 'geometry', stylers: [{ color: '#2a313a' }] },
    { featureType: 'water', elementType: 'geometry', stylers: [{ color: '#0f2b45' }] },
];

function applyMapThemeFromSystem() {
    if (!map) {
        return;
    }

    if (GOOGLE_MAPS_MAP_ID) {
        return;
    }

    const prefersDark = window.matchMedia(MAP_THEME_MEDIA_QUERY).matches;

    // Explicit styles update reliably when the system theme changes at runtime.
    map.setOptions({ styles: prefersDark ? MAP_DARK_STYLE_FALLBACK : null });
}

function getLocationInputElement() {
    return locationInputElement || document.getElementById('location-input');
}

function setLocationInputValue(value) {
    const input = getLocationInputElement();
    if (!input) {
        return;
    }

    if ('value' in input) {
        input.value = value;
        return;
    }

    input.setAttribute('value', value);
}

function setLocationInputPlaceholder(value) {
    const input = getLocationInputElement();
    if (!input) {
        return;
    }

    if ('placeholder' in input) {
        input.placeholder = value;
    } else {
        input.setAttribute('placeholder', value);
    }
}

function setLocationInputDisabled(isDisabled) {
    const input = getLocationInputElement();
    if (!input) {
        return;
    }

    if ('disabled' in input) {
        input.disabled = isDisabled;
    } else if (isDisabled) {
        input.setAttribute('disabled', '');
    } else {
        input.removeAttribute('disabled');
    }
}

function setLocationInputOpacity(opacity) {
    const input = getLocationInputElement();
    if (!input) {
        return;
    }

    input.style.opacity = opacity;
}

function focusLocationInput() {
    const input = getLocationInputElement();
    if (!input || typeof input.focus !== 'function') {
        return;
    }

    input.focus();
}

// toLatLngLiteral turns a Google Maps LatLng (lat() and lng() methods) or a
// {lat, lng} literal into a {lat, lng} literal, or null if it has no finite
// coordinates.
function toLatLngLiteral(position) {
    if (!position) {
        return null;
    }

    const lat = typeof position.lat === 'function' ? position.lat() : position.lat;
    const lng = typeof position.lng === 'function' ? position.lng() : position.lng;
    if (!Number.isFinite(lat) || !Number.isFinite(lng)) {
        return null;
    }

    return { lat, lng };
}

function getMapCenterLiteral(targetMap = map) {
    return toLatLngLiteral(targetMap?.getCenter?.());
}

function getCurrentMapViewState() {
    const center = getMapCenterLiteral();
    const zoom = map?.getZoom?.();

    return {
        center: center || { lat: 54.23782, lng: -4.555111 },
        zoom: Number.isFinite(zoom) ? zoom : 6,
    };
}

function buildMapOptions(viewState = null) {
    const mapOptions = {
        zoom: viewState?.zoom ?? 6,
        center: viewState?.center ?? { lat: 54.23782, lng: -4.555111 },
        mapTypeControl: true,
        streetViewControl: false,
        clickableIcons: false,
        //renderingType: RenderingType.VECTOR,
    };

    if (GOOGLE_MAPS_MAP_ID) {
        mapOptions.mapId = GOOGLE_MAPS_MAP_ID;

        const colorScheme = google.maps.ColorScheme;
        if (colorScheme?.DARK && colorScheme?.LIGHT) {
            mapOptions.colorScheme = window.matchMedia(MAP_THEME_MEDIA_QUERY).matches
                ? colorScheme.DARK
                : colorScheme.LIGHT;
        }
    }

    return mapOptions;
}

function createMapInstance(viewState = null) {
    map = new google.maps.Map(document.getElementById('map'), buildMapOptions(viewState));

    if (!GOOGLE_MAPS_MAP_ID) {
        applyMapThemeFromSystem();
    }
}

function applyAutocompleteRestriction(targetAutocomplete) {
    if (!targetAutocomplete) {
        return;
    }

    targetAutocomplete.includedRegionCodes = ['gb'];
    targetAutocomplete.locationRestriction = UK_AUTOCOMPLETE_BOUNDS;
}

function buildLocationMarkerOptions(position, title, zIndex, color, markerShape = 'pin') {
    return {
        position,
        map,
        title,
        zIndex,
        markerShape,
        pinOptions: {
            scale: 0.8,
            background: color,
            borderColor: '#ffffff',
            glyphColor: color,
        },
    };
}

function rebuildMapForThemeChange() {
    if (!map) {
        return;
    }

    if (!GOOGLE_MAPS_MAP_ID) {
        applyMapThemeFromSystem();
        return;
    }

    const viewState = getCurrentMapViewState();
    const previousSearchMarker = markersById.get('search-location');
    const previousSearchPosition = toLatLngLiteral(previousSearchMarker ? getMarkerPosition(previousSearchMarker) : null);
    const selectedMarkerId = selectedStationMarkerId;
    const routedStationId = activeRouteStationId;

    clearTimeout(debounceTimer);
    abortController?.abort();
    clearActiveRoutePolylines();

    markersById.forEach(marker => {
        removeMarker(marker);
    });
    infoWindowsById.forEach(infoWindow => {
        infoWindow.close();
    });

    markersById = new Map();
    infoWindowsById = new Map();

    createMapInstance(viewState);

    if (typeof requestStationsForCurrentView === 'function') {
        map.addListener('idle', requestStationsForCurrentView);
    }

    if (placesAutocomplete) {
        applyAutocompleteRestriction(placesAutocomplete);
    }

    if (previousSearchPosition) {
        const rebuiltSearchMarker = createMapMarker(buildLocationMarkerOptions(
            previousSearchPosition,
            'Search Location',
            999999,
            MARKER_COLOR_DEFAULT,
            'circle',
        ));
        markersById.set('search-location', rebuiltSearchMarker);

        if (!searchLocationInfoWindow) {
            searchLocationInfoWindow = new google.maps.InfoWindow({
                content: getSearchLocationInfoContent(),
            });
        }

        addMarkerClickListener(rebuiltSearchMarker, () => {
            openSearchLocationInfoWindow();
        });
    }

    if (userLat != null && userLng != null) {
        const rebuiltUserMarker = createMapMarker(buildLocationMarkerOptions(
            { lat: userLat, lng: userLng },
            'Your Location',
            USER_MARKER_Z_INDEX,
            MARKER_COLOR_DEFAULT,
            'circle',
        ));
        markersById.set('user-location', rebuiltUserMarker);

        if (!userLocationInfoWindow) {
            userLocationInfoWindow = new google.maps.InfoWindow({
                content: getUserLocationInfoContent(),
            });
        }

        addMarkerClickListener(rebuiltUserMarker, () => {
            openUserLocationInfoWindow();
        });
    }

    if (isFollowingMyLocation) {
        setFollowMeMode();
    } else if (previousSearchPosition) {
        setSearchLocationMode(previousSearchPosition.lat, previousSearchPosition.lng);
    } else {
        updateFollowMeUI();
    }

    if (latestPins) {
        renderPins(latestPins);
        renderStationInfo(latestPins);
    }

    if (routedStationId) {
        showRouteForStation(routedStationId);
        return;
    }

    if (selectedMarkerId) {
        openStationInfoWindow(selectedMarkerId);
    }
}

function handleMapThemeChange() {
    if (GOOGLE_MAPS_MAP_ID) {
        rebuildMapForThemeChange();
        return;
    }

    applyMapThemeFromSystem();
}

function loadSortOptionPreference() {
    return readStoredValue(SORT_OPTION_STORAGE_KEY);
}

function persistSortOptionPreference(value) {
    writeStoredValue(SORT_OPTION_STORAGE_KEY, value || 'distance');
}

function startLocatingUser() {
    isLocatingUser = true;
    if (locatingUserTimeoutId) {
        clearTimeout(locatingUserTimeoutId);
    }

    locatingUserTimeoutId = setTimeout(() => {
        if (!isLocatingUser) {
            return;
        }

        localConsole('warn', 'Geolocation request timed out, location button re-enabled');

        if (navigator.permissions?.query) {
            navigator.permissions.query({ name: 'geolocation' }).then(result => {
                localConsole('warn', `[GEO] Permission state after timeout: ${result.state}`);
            }).catch(() => {
                // Ignore permissions API errors; not supported in some browsers.
            });
        }

        if (navigator.geolocation) {
            navigator.geolocation.getCurrentPosition((position) => {
                userLat = position.coords.latitude;
                userLng = position.coords.longitude;
                applyPendingFollowMeLocation(userLat, userLng);
                stopLocatingUser();
            }, (error) => {
                // Cached fallback can legitimately timeout quickly when no cached position exists.
                if (error?.code !== 3) {
                    logGeolocationError('fallback getCurrentPosition', error);
                }
                stopLocatingUser();
            }, GEOLOCATION_FALLBACK_OPTIONS);
            return;
        }

        stopLocatingUser();
    }, GEOLOCATE_TIMEOUT_MS);

}

function stopLocatingUser() {
    isLocatingUser = false;
    if (locatingUserTimeoutId) {
        clearTimeout(locatingUserTimeoutId);
        locatingUserTimeoutId = null;
    }
    hideRetryLocationButton();
}

// --- Retry Location Button Logic ---
// The "Retry" link in the location hint is wired here rather than with an
// inline onclick, which a Content-Security-Policy would block.
document.getElementById('retry-location-hint')?.addEventListener('click', event => {
    if (event.target.closest('.retry-location-link')) {
        centerMapOnUserLocation();
    }
});

function showRetryLocationButton() {
    let input = getLocationInputElement();
    if (!input) return;
    let existing = document.getElementById('retry-location-btn');
    if (existing) return;
    const btn = document.createElement('button');
    btn.id = 'retry-location-btn';
    btn.type = 'button';
    btn.textContent = 'Retry Location';
    btn.onclick = () => {
        hideRetryLocationButton();
        centerMapOnUserLocation();
    };
    input.parentNode.insertBefore(btn, input.nextSibling);

    // Show the retry location hint
    const hint = document.getElementById('retry-location-hint');
    if (hint) {
        hint.hidden = false;
    }
}

function hideRetryLocationButton() {
    const btn = document.getElementById('retry-location-btn');
    if (btn && btn.parentNode) {
        btn.parentNode.removeChild(btn);
    }

    // Hide the retry location hint
    const hint = document.getElementById('retry-location-hint');
    if (hint) {
        hint.hidden = true;
    }
}

const RETRY_LOCATION_HINT_HTML = 'Location access was denied. <button type="button" class="link-button retry-location-link">Retry</button> or allow location in your browser settings.';
const BLOCKED_LOCATION_HINT_HTML = 'Location access is <b>blocked</b>. Please enable it in your browser settings.';

function showLocationHint(html) {
    const hint = document.getElementById('retry-location-hint');
    if (!hint) {
        return;
    }
    hint.innerHTML = html;
    hint.hidden = false;
}

// Shows why location is unavailable: blocked for good (the user must change
// browser settings) or just denied this time (offer a retry).
function handleGeolocationPermissionDenied() {
    if (!navigator.permissions?.query) {
        showLocationHint(RETRY_LOCATION_HINT_HTML);
        return;
    }

    navigator.permissions.query({ name: 'geolocation' })
        .then(result => {
            showLocationHint(result.state === 'denied' ? BLOCKED_LOCATION_HINT_HTML : RETRY_LOCATION_HINT_HTML);
        })
        .catch(() => {
            showLocationHint(RETRY_LOCATION_HINT_HTML);
        });
}

function logGeolocationError(context, error) {
    const code = error?.code;
    const message = error?.message || 'Unknown geolocation error';

    switch (code) {
    case 1:
        localConsole('warn', `[GEO] ${context}: permission denied (${message})`);
        showRetryLocationButton();
        handleGeolocationPermissionDenied();
        break;
    case 2:
        localConsole('warn', `[GEO] ${context}: position unavailable (${message})`);
        break;
    case 3:
        localConsole('warn', `[GEO] ${context}: request timed out (${message})`);
        break;
    default:
        localConsole('warn', `[GEO] ${context}: ${message}`);
    }
}

function isMobileLayout() {
    return window.innerWidth <= INFO_PANEL_MOBILE_BREAKPOINT;
}

// localStorage can throw when storage is blocked (private modes, strict
// cookie settings, sandboxed frames); the panel then just isn't remembered.
function readStoredValue(key) {
    try {
        return localStorage.getItem(key);
    } catch {
        return null;
    }
}

function writeStoredValue(key, value) {
    try {
        localStorage.setItem(key, value);
    } catch {
        // Ignore storage failures.
    }
}

function loadInfoPanelState() {
    const storedValue = readStoredValue(INFO_PANEL_STORAGE_KEY);
    if (storedValue === 'open') {
        isInfoPanelOpen = true;
        return;
    }

    if (storedValue === 'closed') {
        isInfoPanelOpen = false;
        return;
    }

    isInfoPanelOpen = !isMobileLayout();
}

function persistInfoPanelState() {
    writeStoredValue(INFO_PANEL_STORAGE_KEY, isInfoPanelOpen ? 'open' : 'closed');
}

function applyInfoPanelState() {
    const body = document.body;
    const menuToggle = document.getElementById('menu-toggle');

    if (!body || !menuToggle) {
        return;
    }

    const mobile = isMobileLayout();

    body.classList.toggle('mobile-layout', mobile);
    body.classList.toggle('desktop-layout', !mobile);
    body.classList.toggle('info-open', isInfoPanelOpen);
    body.classList.toggle('info-closed', !isInfoPanelOpen);
    menuToggle.classList.toggle('is-open', isInfoPanelOpen);

    menuToggle.setAttribute('aria-expanded', String(isInfoPanelOpen));
    menuToggle.setAttribute('aria-label', isInfoPanelOpen ? 'Hide station list panel' : 'Show station list panel');
}

function setInfoPanelOpen(isOpen) {
    isInfoPanelOpen = isOpen;
    persistInfoPanelState();
    applyInfoPanelState();
}

function toggleInfoPanel() {
    setInfoPanelOpen(!isInfoPanelOpen);
}

function closeInfoPanelForMapInteraction() {
    if (isMobileLayout() && isInfoPanelOpen) {
        setInfoPanelOpen(false);
    }
}

function initInfoPanelControls() {
    const menuToggle = document.getElementById('menu-toggle');
    const infoPanel = document.getElementById('info');

    if (!menuToggle || !infoPanel) {
        return;
    }

    menuToggle.addEventListener('click', event => {
        event.preventDefault();
        toggleInfoPanel();
    });

    window.addEventListener('resize', () => {
        applyInfoPanelState();
    });

    document.addEventListener('pointerdown', event => {
        if (!isMobileLayout() || !isInfoPanelOpen) {
            return;
        }

        const target = event.target;
        if (!(target instanceof Node)) {
            return;
        }

        if (!infoPanel.contains(target) && !menuToggle.contains(target)) {
            setInfoPanelOpen(false);
        }
    });

    document.addEventListener('keydown', event => {
        if (event.key === 'Escape' && isInfoPanelOpen) {
            setInfoPanelOpen(false);
        }
    });

    loadInfoPanelState();
    applyInfoPanelState();
}

function createMapMarkerContent(pinOptions = {}) {
    const PinElement = google.maps.marker?.PinElement || google.maps.PinElement;
    if (typeof PinElement !== 'function') {
        return null;
    }

    const pin = new PinElement(pinOptions);
    return pin || null;
}

function createCircleMarkerContent(color, size = 16) {
    const markerEl = document.createElement('div');
    markerEl.style.width = `${size}px`;
    markerEl.style.height = `${size}px`;
    markerEl.style.borderRadius = '50%';
    markerEl.style.backgroundColor = color;
    markerEl.style.border = '2px solid #ffffff';
    markerEl.style.boxSizing = 'border-box';
    markerEl.style.boxShadow = '0 0 0 1px rgba(0, 0, 0, 0.08)';
    return markerEl;
}

function createMapMarker({ map, position, title, zIndex, pinOptions, markerShape = 'pin' }) {
    const AdvancedMarkerElement = google.maps.marker?.AdvancedMarkerElement || google.maps.AdvancedMarkerElement;
    if (typeof AdvancedMarkerElement !== 'function') {
        throw new Error('AdvancedMarkerElement is unavailable; ensure the marker library is loaded.');
    }

    const markerContent = markerShape === 'circle'
        ? createCircleMarkerContent(pinOptions?.background || MARKER_COLOR_DEFAULT)
        : createMapMarkerContent(pinOptions);

    const marker = new AdvancedMarkerElement({
        map,
        position,
        title,
        zIndex,
        gmpClickable: true,
        content: markerContent,
    });

    marker.__isAdvancedMarker = true;
    marker.__defaultMap = map;
    marker.__markerShape = markerShape;
    return marker;
}

function setMarkerPosition(marker, position) {
    if (marker?.__isAdvancedMarker) {
        marker.position = position;
    }
}

function getMarkerPosition(marker) {
    if (marker?.__isAdvancedMarker) {
        return marker.position;
    }

    return null;
}

function setMarkerTitle(marker, title) {
    if (marker?.__isAdvancedMarker) {
        marker.title = title;
    }
}

function setMarkerZIndex(marker, zIndex) {
    if (marker?.__isAdvancedMarker) {
        marker.zIndex = zIndex;
    }
}

function setMarkerVisible(marker, isVisible) {
    if (marker?.__isAdvancedMarker) {
        marker.map = isVisible ? marker.__defaultMap : null;
    }
}

function setMarkerColor(marker, color) {
    if (!marker) {
        return;
    }

    if (marker.__isAdvancedMarker) {
        if (marker.__markerShape === 'circle') {
            marker.content = createCircleMarkerContent(color);
        } else {
            marker.content = createMapMarkerContent({
                scale: 1,
                background: color,
                borderColor: '#ffffff',
                glyphColor: color,
            });
        }
    }
}

function removeMarker(marker) {
    if (marker?.__isAdvancedMarker) {
        marker.map = null;
    }
}

function addMarkerClickListener(marker, handler) {
    if (marker?.__isAdvancedMarker && typeof marker.addEventListener === 'function') {
        marker.addEventListener('gmp-click', handler);
        return;
    }

    marker?.addListener?.('click', handler);
}

function updateFollowMeUI() {
    setLocationInputDisabled(false);
    setLocationInputOpacity('1');
}

function populateFollowMeLocationInput(lat, lng) {
    const geocoder = new google.maps.Geocoder();

    geocoder.geocode({ location: { lat, lng } }, (results, status) => {
        if (isFollowingMyLocation && status === 'OK' && results[0]) {
            userEstimatedAddress = results[0].formatted_address;
            setLocationInputValue(userEstimatedAddress);
        } else if (status !== 'OK') {
            localConsole('warn', 'Reverse geocoding failed:', status);
        }

        setLocationInputPlaceholder('Enter a location');
    });
}

function getUserLocationInfoContent() {
    const safeAddress = escapeHtml(userEstimatedAddress || 'Address unavailable');
    return `
        <div class="info-window">
            <h3>My location</h3>
            <p class="address">📍 ${safeAddress}</p>
        </div>
    `;
}

function openUserLocationInfoWindow() {
    const userMarker = markersById.get('user-location');
    if (!userMarker || !userLocationInfoWindow) {
        return;
    }

    userLocationInfoWindow.setContent(getUserLocationInfoContent());
    userLocationInfoWindow.open({ map, anchor: userMarker });
}

function populateSearchLocationAddress(lat, lng) {
    const geocoder = new google.maps.Geocoder();
    geocoder.geocode({ location: { lat, lng } }, (results, status) => {
        if (status === 'OK' && results[0]) {
            searchSetAddress = results[0].formatted_address;
        } else if (status !== 'OK') {
            localConsole('warn', 'Search location reverse geocoding failed:', status);
        }
    });
}

function getSearchLocationInfoContent() {
    const safeAddress = escapeHtml(searchSetAddress || 'Address unavailable');
    return `
        <div class="info-window">
            <h3>Set location</h3>
            <p class="address">📍 ${safeAddress}</p>
        </div>
    `;
}

function openSearchLocationInfoWindow() {
    const searchMarker = markersById.get('search-location');
    if (!searchMarker || !searchLocationInfoWindow) {
        return;
    }

    searchLocationInfoWindow.setContent(getSearchLocationInfoContent());
    searchLocationInfoWindow.open({ map, anchor: searchMarker });
}

function applyPendingFollowMeLocation(lat, lng) {
    if (!pendingFollowMeLocationRequest || !isFollowingMyLocation) {
        return;
    }

    pendingFollowMeLocationRequest = false;
    map.setCenter({ lat, lng });
    map.setZoom(13);
    populateFollowMeLocationInput(lat, lng);
}

function setFollowMeMode() {
    isFollowingMyLocation = true;
    setLocationInputValue('');
    setLocationInputPlaceholder('Enter a location');

    markersById.forEach((marker, id) => {
        if (id === 'search-location') {
            setMarkerVisible(marker, false);
        } else if (id === 'user-location') {
            setMarkerVisible(marker, true);
            setMarkerColor(marker, MARKER_COLOR_DEFAULT);
            setMarkerZIndex(marker, USER_MARKER_Z_INDEX);
        }
    });

    updateFollowMeUI();
}

function setSearchLocationMode(lat, lng) {
    isFollowingMyLocation = false;

    markersById.forEach((marker, id) => {
        if (id === 'user-location') {
            setMarkerVisible(marker, false);
        } else if (id === 'search-location') {
            setMarkerVisible(marker, true);
            setMarkerColor(marker, MARKER_COLOR_DEFAULT);
            setMarkerZIndex(marker, USER_MARKER_Z_INDEX);
        }
    });

    updateFollowMeUI();
}

function getStationRequestOrigin() {
    if (isFollowingMyLocation) {
        if (userLat != null && userLng != null) {
            return { lat: userLat, lng: userLng };
        }
        return null;
    }

    const searchMarker = markersById.get('search-location');
    const searchPosition = toLatLngLiteral(searchMarker ? getMarkerPosition(searchMarker) : null);
    if (searchPosition) {
        return searchPosition;
    }

    if (userLat != null && userLng != null) {
        return { lat: userLat, lng: userLng };
    }

    return null;
}

function getFuelTypeLabel(fuelType) {
    const labels = {
        E10: 'Petrol (E10)',
        E5: 'Premium Petrol (E5)',
        B7_STANDARD: 'Diesel (B7)',
        B7_PREMIUM: 'Premium Diesel (B7)',
        HVO: 'Renewable Diesel (HVO)',
        B10: 'Diesel (B10)',
    };

    return labels[fuelType] || fuelType;
}

function compareFuelTypes(left, right) {
    const leftIndex = FUEL_TYPE_DISPLAY_ORDER.indexOf(left);
    const rightIndex = FUEL_TYPE_DISPLAY_ORDER.indexOf(right);

    if (leftIndex === -1 && rightIndex === -1) {
        return String(left).localeCompare(String(right));
    }

    if (leftIndex === -1) {
        return 1;
    }

    if (rightIndex === -1) {
        return -1;
    }

    return leftIndex - rightIndex;
}

function getSortedPrices(prices) {
    if (!Array.isArray(prices)) {
        return [];
    }

    return [...prices].sort((left, right) => compareFuelTypes(left.fuel_type, right.fuel_type));
}

// updateMapKey shows the colour key while the pins are coloured by the price
// of a fuel, and its "out of date" entry only when a grey pin is in view.
function updateMapKey(selectedFuelType, colorByPinId) {
    const key = document.getElementById('map-key');
    if (!key) {
        return;
    }

    key.hidden = !selectedFuelType;
    if (!selectedFuelType) {
        return;
    }

    const title = document.getElementById('map-key-title');
    if (title) {
        title.textContent = `${getFuelTypeLabel(selectedFuelType)} prices in view`;
    }
    const staleEntry = document.getElementById('map-key-stale');
    if (staleEntry) {
        staleEntry.hidden = ![...colorByPinId.values()].includes(MARKER_COLOR_STALE);
    }
}

// getFuelPriceForType returns the station's price for fuelType and whether
// it may be out of date, or null if the station has no price for it.
function getFuelPriceForType(pin, fuelType) {
    if (!Array.isArray(pin?.prices)) {
        return null;
    }

    const matchingPrice = pin.prices.find(price => price?.fuel_type === fuelType);
    if (!matchingPrice) {
        return null;
    }

    const numericPrice = Number(matchingPrice.price);
    if (!Number.isFinite(numericPrice)) {
        return null;
    }
    return { price: numericPrice, isStale: isPriceStale(matchingPrice.updated_at) };
}

function buildMarkerColorByPinId(pinList, selectedFuelType) {
    const colorByPinId = new Map();

    if (!selectedFuelType) {
        pinList.forEach(pin => {
            colorByPinId.set(String(pin.id), MARKER_COLOR_DEFAULT);
        });
        return colorByPinId;
    }

    // Only up-to-date prices are ranked, so an old low price cannot show as
    // the cheapest. Stations with only an old price are grey.
    const pricedPins = [];
    pinList.forEach(pin => {
        const id = String(pin.id);
        const fuelPrice = getFuelPriceForType(pin, selectedFuelType);
        if (fuelPrice?.isStale) {
            colorByPinId.set(id, MARKER_COLOR_STALE);
        } else if (fuelPrice) {
            pricedPins.push({ id, price: fuelPrice.price });
        }
    });

    if (pricedPins.length === 0) {
        pinList.forEach(pin => {
            const id = String(pin.id);
            if (!colorByPinId.has(id)) {
                colorByPinId.set(id, MARKER_COLOR_EXPENSIVE);
            }
        });
        return colorByPinId;
    }

    const sortedPrices = pricedPins.map(entry => entry.price).sort((a, b) => a - b);
    const lowThreshold = sortedPrices[Math.floor((sortedPrices.length - 1) / 3)];
    const highThreshold = sortedPrices[Math.floor(((sortedPrices.length - 1) * 2) / 3)];

    pricedPins.forEach(entry => {
        if (entry.price <= lowThreshold) {
            colorByPinId.set(entry.id, MARKER_COLOR_CHEAPEST);
            return;
        }
        if (entry.price <= highThreshold) {
            colorByPinId.set(entry.id, MARKER_COLOR_MEDIUM);
            return;
        }
        colorByPinId.set(entry.id, MARKER_COLOR_EXPENSIVE);
    });

    pinList.forEach(pin => {
        const id = String(pin.id);
        if (!colorByPinId.has(id)) {
            colorByPinId.set(id, MARKER_COLOR_EXPENSIVE);
        }
    });

    return colorByPinId;
}

function getSortedPinsForSelection(pinList) {
    const sortValue = document.getElementById('sort-options')?.value || 'distance';
    if (sortValue === 'distance') {
        return pinList;
    }

    // Up-to-date prices first, cheapest first; then prices that may be out of
    // date, cheapest first; then stations without a price, by name.
    const rank = fuelPrice => (fuelPrice == null ? 2 : (fuelPrice.isStale ? 1 : 0));
    return [...pinList].sort((left, right) => {
        const leftPrice = getFuelPriceForType(left, sortValue);
        const rightPrice = getFuelPriceForType(right, sortValue);
        const rankDifference = rank(leftPrice) - rank(rightPrice);
        if (rankDifference !== 0) {
            return rankDifference;
        }
        if (leftPrice == null) {
            return String(left.name || '').localeCompare(String(right.name || ''));
        }
        return leftPrice.price - rightPrice.price;
    });
}

function getSelectedFuelSortValue() {
    const selectedValue = document.getElementById('sort-options')?.value || 'distance';
    return selectedValue === 'distance' ? null : selectedValue;
}

function getFuelTypeLabelHtml(fuelType, selectedFuelType) {
    const label = escapeHtml(getFuelTypeLabel(fuelType));
    if (selectedFuelType && selectedFuelType === fuelType) {
        return `<strong>${label}</strong>`;
    }

    return label;
}

// formatPrice shows a price in pence per litre, e.g. 152.9 -> "152.9p".
function formatPrice(price) {
    const pence = Number(price);
    return Number.isFinite(pence) ? `${pence.toFixed(1)}p` : String(price);
}

function getFuelPriceHtml(fuelType, price, selectedFuelType) {
    const safePrice = escapeHtml(formatPrice(price));
    if (selectedFuelType && selectedFuelType === fuelType) {
        return `<strong>${safePrice}</strong>`;
    }

    return safePrice;
}

function getDistanceHtml(distance, isDistanceSelected) {
    // Hide if distance is null, undefined, or exactly 0
    if (distance == null || distance === 0) {
        return '';
    }
    const roundedText = distance.toFixed(2);
    const valueText = `${roundedText} ${roundedText === '1.00' ? 'mile' : 'miles'}`;
    const safeValueText = escapeHtml(valueText);

    if (isDistanceSelected) {
        return `<strong><span class="title">📏 Distance: </span>${safeValueText}</strong>`;
    }

    return `<span class="title">📏 Distance: </span>${safeValueText}`;
}

// ---------------------------------------------------------------------------
// Station details: price age, opening hours, facilities
// ---------------------------------------------------------------------------

// isPriceStale reports whether a price last updated at updatedAt (RFC 3339)
// may be out of date. An unknown update time is not counted as stale.
function isPriceStale(updatedAt, now = Date.now()) {
    const time = Date.parse(updatedAt);
    return Number.isFinite(time) && now - time >= STALE_PRICE_DAYS * 24 * 60 * MS_PER_MINUTE;
}

// getPriceUpdatedInfo describes how long ago a price was updated, or returns
// null if the time is unknown.
function getPriceUpdatedInfo(updatedAt, now = Date.now()) {
    const time = Date.parse(updatedAt);
    if (!updatedAt || !Number.isFinite(time)) {
        return null;
    }

    const minutes = Math.max(0, now - time) / MS_PER_MINUTE;
    const days = Math.floor(minutes / (24 * 60));
    let text;
    if (minutes < 1) {
        text = 'just now';
    } else if (minutes < 60) {
        text = relativeTimeFormat.format(-Math.floor(minutes), 'minute');
    } else if (minutes < 24 * 60) {
        text = relativeTimeFormat.format(-Math.floor(minutes / 60), 'hour');
    } else if (days < 60) {
        text = relativeTimeFormat.format(-days, 'day');
    } else {
        text = relativeTimeFormat.format(-Math.floor(days / 30), 'month');
    }

    return {
        text,
        isStale: isPriceStale(updatedAt, now),
        fullDate: londonDateTimeFormat.format(new Date(time)),
    };
}

function getPriceUpdatedCellHtml(updatedAt) {
    const info = getPriceUpdatedInfo(updatedAt);
    if (!info) {
        return '<td class="price-updated"></td>';
    }

    const staleClass = info.isStale ? ' is-stale' : '';
    const staleMark = info.isStale
        ? '<span aria-hidden="true">⚠️ </span>'
        : '';
    const staleText = info.isStale
        ? '<span class="visually-hidden"> (may be out of date)</span>'
        : '';
    const title = `Updated ${info.fullDate}${info.isStale ? '. This price may be out of date.' : ''}`;
    return `<td class="price-updated${staleClass}">${staleMark}<time datetime="${escapeHtml(updatedAt)}" title="${escapeHtml(title)}">${escapeHtml(info.text)}</time>${staleText}</td>`;
}

function getPricesTableHtml(pin, selectedFuelType) {
    const sortedPrices = getSortedPrices(pin?.prices);
    const rows = sortedPrices.length > 0
        ? sortedPrices.map(p => `<tr><td class="price-label">${getFuelTypeLabelHtml(p.fuel_type, selectedFuelType)}</td><td class="price-value">${getFuelPriceHtml(p.fuel_type, p.price, selectedFuelType)}</td>${getPriceUpdatedCellHtml(p.updated_at)}</tr>`).join('')
        : '<tr><td colspan="3">No price data available</td></tr>';
    return `<table class="prices"><thead><tr><th scope="col">Fuel type</th><th scope="col">Price</th><th scope="col">Updated</th></tr></thead><tbody>${rows}</tbody></table>`;
}

// getLondonNow returns the UK day of the week (0 = Monday) and minutes
// after midnight, or null if the browser cannot tell.
function getLondonNow(date = new Date()) {
    const parts = {};
    londonClockFormat.formatToParts(date).forEach(part => {
        parts[part.type] = part.value;
    });
    const day = LONDON_WEEKDAYS.indexOf(parts.weekday);
    const minutes = Number(parts.hour) * 60 + Number(parts.minute);
    if (day < 0 || !Number.isFinite(minutes)) {
        return null;
    }
    return { day, minutes };
}

// parseHoursSpec reads one day from the server: "24h", "closed",
// "HH:MM-HH:MM" (24:00 is midnight; a close before the open time is after
// midnight), or anything else for unknown (null).
function parseHoursSpec(spec) {
    if (spec === '24h') {
        return { kind: 'all-day' };
    }
    if (spec === 'closed') {
        return { kind: 'closed' };
    }
    const match = /^(\d{2}):(\d{2})-(\d{2}):(\d{2})$/.exec(spec || '');
    if (!match) {
        return null;
    }
    const [openHour, openMinute, closeHour, closeMinute] = match.slice(1).map(Number);
    return { kind: 'open', open: openHour * 60 + openMinute, close: closeHour * 60 + closeMinute };
}

function closesAfterMidnight(hours) {
    return hours?.kind === 'open' && hours.close < hours.open;
}

// formatClock shows minutes after midnight as "06:30", or "midnight".
function formatClock(minutes) {
    if (minutes === 0 || minutes === 24 * 60) {
        return 'midnight';
    }
    const hh = String(Math.floor(minutes / 60)).padStart(2, '0');
    const mm = String(minutes % 60).padStart(2, '0');
    return `${hh}:${mm}`;
}

function formatHoursSpec(spec) {
    const hours = parseHoursSpec(spec);
    switch (hours?.kind) {
    case 'all-day':
        return 'Open 24 hours';
    case 'closed':
        return 'Closed';
    case 'open':
        return `${formatClock(hours.open)} to ${formatClock(hours.close)}`;
    default:
        return 'Not given';
    }
}

// getOpenUntilText says until when a station that is open today stays open.
// Closing at midnight is not closing when tomorrow's hours start at
// midnight: then it is open overnight, or until tomorrow's closing time.
function getOpenUntilText(today, tomorrowSpec) {
    if (today.close === 24 * 60) {
        const tomorrow = parseHoursSpec(tomorrowSpec);
        if (tomorrow?.kind === 'all-day') {
            return 'Open overnight';
        }
        if (tomorrow?.kind === 'open' && tomorrow.open === 0) {
            return `Open until ${formatClock(tomorrow.close)}`;
        }
    }
    return `Open until ${formatClock(today.close)}`;
}

// getOpenStatus says whether the station is open now, from its usual hours,
// or returns null if its hours for now are unknown. Bank holidays are not
// taken into account.
function getOpenStatus(openingHours, now = getLondonNow()) {
    const days = openingHours?.days;
    if (!now || !Array.isArray(days) || days.length !== 7) {
        return null;
    }

    const yesterday = parseHoursSpec(days[(now.day + 6) % 7]);
    if (closesAfterMidnight(yesterday) && now.minutes < yesterday.close) {
        return { isOpen: true, text: `Open until ${formatClock(yesterday.close)}` };
    }

    const today = parseHoursSpec(days[now.day]);
    switch (today?.kind) {
    case 'all-day':
        return { isOpen: true, text: 'Open 24 hours' };
    case 'closed':
        return { isOpen: false, text: 'Closed today' };
    case 'open':
        if (now.minutes < today.open) {
            return { isOpen: false, text: `Closed, opens at ${formatClock(today.open)}` };
        }
        if (closesAfterMidnight(today) || now.minutes < today.close) {
            return { isOpen: true, text: getOpenUntilText(today, days[(now.day + 1) % 7]) };
        }
        return { isOpen: false, text: 'Closed for the day' };
    default:
        return null;
    }
}

// The open/closed tags are worked out when stations are drawn, and stations
// are only fetched again when the map moves. refreshOpenStatuses redraws the
// latest stations, without fetching, when a tag would now read differently,
// so a page left open does not keep saying "Open" after closing time. It
// redraws only then, so the list is not rebuilt (losing focus) needlessly.
const OPEN_STATUS_REFRESH_MS = 60 * 1000;
let lastOpenStatusSignature = '';

function getOpenStatusSignature(pins, now = getLondonNow()) {
    const pinList = Array.isArray(pins?.data) ? pins.data : [];
    return pinList.map(pin => getOpenStatus(pin?.opening_hours, now)?.text || '').join('|');
}

function refreshOpenStatuses() {
    if (!latestPins || document.hidden) {
        return;
    }
    const signature = getOpenStatusSignature(latestPins);
    if (signature === lastOpenStatusSignature) {
        return;
    }
    renderPins(latestPins);
    renderStationInfo(latestPins);
}

// getStationTagsHtml shows whether the station is open at now (see
// getLondonNow) and what kind of station it is.
function getStationTagsHtml(pin, now) {
    const tags = [];
    const status = getOpenStatus(pin?.opening_hours, now);
    if (status) {
        tags.push(`<span class="tag ${status.isOpen ? 'tag-open' : 'tag-closed'}">${escapeHtml(status.text)}</span>`);
    }
    if (pin?.motorway) {
        tags.push('<span class="tag">Motorway services</span>');
    }
    if (pin?.supermarket) {
        tags.push('<span class="tag">Supermarket</span>');
    }
    return tags.length > 0 ? `<p class="station-tags">${tags.join(' ')}</p>` : '';
}

function getOpeningHoursHtml(pin, now) {
    const hours = pin?.opening_hours;
    if (!Array.isArray(hours?.days) || hours.days.length !== 7) {
        return '';
    }

    const today = now?.day;
    const rows = DAY_NAMES.map((dayName, i) => {
        const todayClass = i === today ? ' class="is-today"' : '';
        return `<tr${todayClass}><th scope="row">${dayName}</th><td>${escapeHtml(formatHoursSpec(hours.days[i]))}</td></tr>`;
    });
    if (hours.bank_holiday) {
        rows.push(`<tr><th scope="row">Bank holidays</th><td>${escapeHtml(formatHoursSpec(hours.bank_holiday))}</td></tr>`);
    }
    const note = hours.bank_holiday
        ? 'As reported by the station.'
        : 'As reported by the station. Hours may differ on bank holidays.';

    return `
        <details class="opening-hours">
            <summary>🕒 Opening hours</summary>
            <table><tbody>${rows.join('')}</tbody></table>
            <p class="note">${note}</p>
        </details>`;
}

function getAmenitiesHtml(pin) {
    const labels = (Array.isArray(pin?.amenities) ? pin.amenities : [])
        .map(code => AMENITY_LABELS[code])
        .filter(Boolean);
    if (labels.length === 0) {
        return '';
    }
    return `<p class="amenities">🧰 Facilities:<br />${labels.map(escapeHtml).join(', ')}</p>`;
}

// How far the current origin may move (in degrees, about 100 m) before a
// route distance measured from the old origin is no longer shown.
const ROUTE_ORIGIN_TOLERANCE_DEGREES = 0.001;

function isSameRouteOrigin(a, b) {
    return a != null && b != null
        && Math.abs(a.lat - b.lat) <= ROUTE_ORIGIN_TOLERANCE_DEGREES
        && Math.abs(a.lng - b.lng) <= ROUTE_ORIGIN_TOLERANCE_DEGREES;
}

// Returns the driving distance to a station if it was measured from the
// current origin, or null (after a search or a move, it no longer applies).
function getRouteDistanceMiles(stationId) {
    const entry = routeDistanceByStationId.get(stationId);
    if (!entry) {
        return null;
    }
    if (!isSameRouteOrigin(entry.origin, getCurrentRouteOrigin())) {
        routeDistanceByStationId.delete(stationId);
        return null;
    }
    return entry.miles;
}

function getDistanceHtmlForPin(pin, isDistanceSelected) {
    const routeDistance = getRouteDistanceMiles(String(pin?.id));
    if (routeDistance != null && routeDistance !== 0) {
        return getDistanceHtml(routeDistance, isDistanceSelected).replace('Distance:', 'Route distance:');
    }

    return getDistanceHtml(pin?.distance, isDistanceSelected);
}

function formatMilesFromMeters(meters) {
    if (!Number.isFinite(meters)) {
        return null;
    }

    return meters * 0.000621371;
}

function clearActiveRoutePolylines() {
    activeRoutePolylines.forEach(polyline => {
        polyline.setMap(null);
    });
    activeRoutePolylines = [];
}

function extractRouteDistanceMiles(route) {
    const legs = Array.isArray(route?.legs) ? route.legs : [];
    const totalMeters = legs.reduce((sum, leg) => {
        const meters = Number(leg?.distanceMeters);
        return Number.isFinite(meters) ? sum + meters : sum;
    }, 0);

    if (totalMeters > 0) {
        return formatMilesFromMeters(totalMeters);
    }

    return null;
}

function getCurrentRouteOrigin() {
    if (isFollowingMyLocation && userLat != null && userLng != null) {
        return { lat: userLat, lng: userLng };
    }

    const searchMarker = markersById.get('search-location');
    if (searchMarker && !isFollowingMyLocation) {
        const position = toLatLngLiteral(getMarkerPosition(searchMarker));
        if (position) {
            return position;
        }
    }

    if (userLat != null && userLng != null) {
        return { lat: userLat, lng: userLng };
    }

    return null;
}

function getPinById(markerId) {
    const pinList = Array.isArray(latestPins?.data) ? latestPins.data : [];
    return pinList.find(pin => String(pin.id) === String(markerId)) || null;
}

async function initDirections() {
    const { Route } = await google.maps.importLibrary('routes');
    routesApiRouteClass = Route;
}

async function requestRoute(origin, destination) {
    if (!routesApiRouteClass) {
        throw new Error('Routes API is not initialized yet');
    }

    const request = {
        origin,
        destination,
        travelMode: 'DRIVING',
        fields: ['legs', 'path', 'viewport'],
    };

    const result = await routesApiRouteClass.computeRoutes(request);
    if (!result?.routes || result.routes.length === 0) {
        throw new Error('No routes found');
    }

    return result.routes[0];
}

async function showRouteForStation(markerId) {
    if (!routesApiRouteClass) {
        localConsole('warn', 'Routes API is not initialized yet');
        return;
    }

    infoWindowsById.forEach(iw => iw.close());
    updateSelectedLocationListItem(null);

    const pin = getPinById(markerId);
    if (!pin || pin.lat == null || pin.lng == null) {
        return;
    }

    const origin = getCurrentRouteOrigin();
    if (!origin) {
        alert('Location not available yet. Please allow location access or search for a location first.');
        return;
    }

    try {
        const route = await requestRoute(origin, { lat: pin.lat, lng: pin.lng });
        const routeMiles = extractRouteDistanceMiles(route);
        activeRouteStationId = String(pin.id);

        clearActiveRoutePolylines();
        activeRoutePolylines = route.createPolylines({
            strokeColor: '#1A73E8',
            strokeOpacity: 0.9,
            strokeWeight: 6,
        });
        activeRoutePolylines.forEach(polyline => {
            polyline.setMap(map);
        });

        if (route.viewport) {
            map.fitBounds(route.viewport, 50);
        }

        if (routeMiles != null) {
            routeDistanceByStationId.set(String(pin.id), { miles: routeMiles, origin });
        }

        if (latestPins) {
            renderPins(latestPins);
            renderStationInfo(latestPins);
        }
    } catch (err) {
        activeRouteStationId = null;
        localConsole('error', err);
        alert('Could not calculate a driving route for this station.');
    }
}

function updateSortOptionsFromPins(pinList) {
    const sortSelect = document.getElementById('sort-options');
    const currentValue = sortSelect.value || 'distance';
    const storedValue = loadSortOptionPreference();
    const previousValue = currentValue !== 'distance' ? currentValue : (storedValue || currentValue);

    const uniqueFuelTypes = new Set();
    pinList.forEach(pin => {
        if (!Array.isArray(pin.prices)) {
            return;
        }

        pin.prices.forEach(price => {
            if (price?.fuel_type) {
                uniqueFuelTypes.add(price.fuel_type);
            }
        });
    });

    const sortedFuelTypes = [...uniqueFuelTypes].sort(compareFuelTypes);

    sortSelect.innerHTML = '';

    const distanceOption = document.createElement('option');
    distanceOption.value = 'distance';
    distanceOption.textContent = 'Nearest first';
    sortSelect.appendChild(distanceOption);

    sortedFuelTypes.forEach(fuelType => {
        const option = document.createElement('option');
        option.value = fuelType;
        option.textContent = `Cheapest ${getFuelTypeLabel(fuelType)}`;
        sortSelect.appendChild(option);
    });

    const hasPreviousOption = previousValue === 'distance' || uniqueFuelTypes.has(previousValue);
    sortSelect.value = hasPreviousOption ? previousValue : 'distance';
    persistSortOptionPreference(sortSelect.value);
}

function escapeHtml(text) {
    return String(text)
        .replace(/&/g, '&amp;')
        .replace(/</g, '&lt;')
        .replace(/>/g, '&gt;')
        .replace(/"/g, '&quot;')
        .replace(/'/g, '&#39;');
}

function getMapsUrl(lat, lng, label) {
    const isIOS = /iPhone|iPad|iPod/i.test(navigator.userAgent);
    const isAndroid = /Android/i.test(navigator.userAgent);
    const encodedLabel = encodeURIComponent(label || `${lat},${lng}`);

    if (isIOS) {
        return `https://maps.apple.com/?ll=${lat},${lng}&q=${encodedLabel}`;
    }

    if (isAndroid) {
        return `geo:${lat},${lng}?q=${lat},${lng}(${encodedLabel})`;
    }

    return `https://www.google.com/maps/search/?api=1&query=${lat},${lng}`;
}

function buildAddressLinkHtml(pin) {
    const addressText = pin?.address || 'No address available';
    if (pin.lat == null || pin.lng == null) {
        return escapeHtml(addressText);
    }

    const mapsUrl = getMapsUrl(pin.lat, pin.lng, pin?.name || addressText);
    return `<a href="${mapsUrl}" target="_blank" rel="noopener noreferrer">${escapeHtml(addressText)}</a>`;
}

function updateSelectedLocationListItem(markerId) {
    selectedStationMarkerId = markerId == null ? null : String(markerId);

    document.querySelectorAll('#location-list .location-list-item').forEach(item => {
        item.classList.toggle('is-selected', item.dataset.markerId === selectedStationMarkerId);
    });
}

function openStationInfoWindow(markerId) {
    const normalizedMarkerId = String(markerId);
    const marker = markersById.get(normalizedMarkerId);
    const infoWindow = infoWindowsById.get(normalizedMarkerId);

    if (!marker || !infoWindow) {
        return;
    }

    infoWindowsById.forEach(iw => iw.close());
    updateSelectedLocationListItem(normalizedMarkerId);
    map.panTo(getMarkerPosition(marker));
    infoWindow.open({ map, anchor: marker });
}

function initMap() {
    createMapInstance();

    const themeMediaQuery = window.matchMedia(MAP_THEME_MEDIA_QUERY);
    if (typeof themeMediaQuery.addEventListener === 'function') {
        themeMediaQuery.addEventListener('change', handleMapThemeChange);
    } else if (typeof themeMediaQuery.addListener === 'function') {
        themeMediaQuery.addListener(handleMapThemeChange);
    }

    initDirections().catch(err => {
        localConsole('error', 'Failed to initialize Routes API:', err);
    });

    // Constantly update a blue dot on the map showing the user's current location, and center the map on it when the page loads
    if (navigator.geolocation) {
        navigator.geolocation.watchPosition((position) => {
            const lat = position.coords.latitude;
            const lon = position.coords.longitude;

            // Cache latest coordinates for station API requests.
            userLat = lat;
            userLng = lon;
            stopLocatingUser();

            // Create or update a marker for the user's location
            if (!markersById.has('user-location')) {
                const userMarker = createMapMarker(buildLocationMarkerOptions(
                    { lat, lng: lon },
                    'Your Location',
                    USER_MARKER_Z_INDEX,
                    MARKER_COLOR_DEFAULT,
                    'circle',
                ));
                markersById.set('user-location', userMarker);

                if (!userLocationInfoWindow) {
                    userLocationInfoWindow = new google.maps.InfoWindow({
                        content: getUserLocationInfoContent(),
                    });
                }

                addMarkerClickListener(userMarker, () => {
                    openUserLocationInfoWindow();
                });
            } else {
                const userMarker = markersById.get('user-location');
                setMarkerPosition(userMarker, { lat, lng: lon });
                setMarkerZIndex(userMarker, USER_MARKER_Z_INDEX);
                setMarkerColor(userMarker, MARKER_COLOR_DEFAULT);
                if (isFollowingMyLocation) {
                    setMarkerVisible(userMarker, true);
                }
            }

            applyPendingFollowMeLocation(lat, lon);
        }, (error) => {
            // Ignore watch timeout noise; user-triggered getCurrentPosition handles first-fix UX.
            if (error?.code !== 3) {
                logGeolocationError('watchPosition', error);
            }
        }, GEOLOCATION_WATCH_OPTIONS);
    }

    // Create bounds to fit all markers
    //const bounds = new google.maps.LatLngBounds();

    requestStationsForCurrentView = function requestStationsForCurrentViewImpl() {
        clearTimeout(debounceTimer);

        const url = new URL('/api/stations', window.location.origin);
        const requestOrigin = getStationRequestOrigin();
        if (requestOrigin) {
            url.searchParams.set('lat', requestOrigin.lat);
            url.searchParams.set('lng', requestOrigin.lng);
        }

        const selectedFuelType = getSelectedFuelSortValue();
        if (selectedFuelType) {
            url.searchParams.set('fuel_type', selectedFuelType);
        }
        if (document.getElementById('exclude-motorway')?.checked) {
            url.searchParams.set('exclude_motorway', 'true');
        }

        const bounds = map.getBounds();
        if (!bounds) {
            return;
        }
        const ne = bounds.getNorthEast();
        const sw = bounds.getSouthWest();

        url.searchParams.set('bbox', `${sw.lat()},${sw.lng()},${ne.lat()},${ne.lng()}`);

        debounceTimer = setTimeout(async () => {
            // Cancel any previous in-flight request
            abortController?.abort();
            abortController = new AbortController();

            try {
                const res = await fetch(url, { signal: abortController.signal });
                if (!res.ok) {
                    // Keep showing the current pins rather than clearing the map.
                    localConsole('error', `Stations request failed with status ${res.status}`);
                    return;
                }
                const pins = await res.json();
                latestPins = pins;
                renderPins(pins);
                renderStationInfo(pins);
            } catch (err) {
                if (err.name === 'AbortError') return; // expected, ignore
                localConsole('error', err);
            }
        }, 200);
    };

    map.addListener('idle', requestStationsForCurrentView);

    const legacyInput = document.getElementById('location-input');
    const sortSelect = document.getElementById('sort-options');

    sortSelect.addEventListener('change', () => {
        persistSortOptionPreference(sortSelect.value || 'distance');

        // Re-render immediately from cached pins so marker categories update even
        // if the network request is slow or aborted.
        if (latestPins) {
            renderPins(latestPins);
            renderStationInfo(latestPins);
        }

        requestStationsForCurrentView();
    });

    const excludeMotorwayCheckbox = document.getElementById('exclude-motorway');
    if (excludeMotorwayCheckbox) {
        excludeMotorwayCheckbox.checked = readStoredValue(EXCLUDE_MOTORWAY_STORAGE_KEY) === 'true';
        excludeMotorwayCheckbox.addEventListener('change', () => {
            writeStoredValue(EXCLUDE_MOTORWAY_STORAGE_KEY, String(excludeMotorwayCheckbox.checked));
            requestStationsForCurrentView();
        });
    }

    const placeAutocomplete = new google.maps.places.PlaceAutocompleteElement();
    placeAutocomplete.id = 'location-input';
    placeAutocomplete.setAttribute('placeholder', 'Enter a location');
    placeAutocomplete.setAttribute('aria-label', 'Enter a location');
    applyAutocompleteRestriction(placeAutocomplete);

    if (legacyInput?.parentNode) {
        legacyInput.parentNode.replaceChild(placeAutocomplete, legacyInput);
    }

    placesAutocomplete = placeAutocomplete;
    locationInputElement = placeAutocomplete;

    placeAutocomplete.addEventListener('gmp-select', async event => {
        const placePrediction = event.placePrediction || event.detail?.placePrediction;
        if (!placePrediction?.toPlace) {
            alert('No details available for this location');
            return;
        }

        const place = placePrediction.toPlace();
        await place.fetchFields({ fields: ['formattedAddress', 'displayName', 'location'] });

        const location = place.location;
        if (!location) {
            alert('No details available for this location');
            return;
        }

        const position = toLatLngLiteral(location);
        if (!position) {
            alert('No details available for this location');
            return;
        }
        const { lat, lng } = position;

        searchSetAddress = place.formattedAddress || place.displayName || null;
        if (!searchSetAddress) {
            populateSearchLocationAddress(lat, lng);
        }

        if (!markersById.has('search-location')) {
            const searchMarker = createMapMarker(buildLocationMarkerOptions(
                { lat, lng },
                'Search Location',
                USER_MARKER_Z_INDEX,
                MARKER_COLOR_CHEAPEST,
                'circle',
            ));
            markersById.set('search-location', searchMarker);

            if (!searchLocationInfoWindow) {
                searchLocationInfoWindow = new google.maps.InfoWindow({
                    content: getSearchLocationInfoContent(),
                });
            }

            addMarkerClickListener(searchMarker, () => {
                openSearchLocationInfoWindow();
            });
        } else {
            const searchMarker = markersById.get('search-location');
            searchMarker.__markerShape = 'circle';
            setMarkerColor(searchMarker, MARKER_COLOR_CHEAPEST);
            setMarkerPosition(searchMarker, { lat, lng });
            setMarkerVisible(searchMarker, true);
        }

        setSearchLocationMode(lat, lng);
        requestStationsForCurrentView?.();

        // Center map on the selected marker itself.
        map.setCenter({ lat, lng });
        map.setZoom(13);
    });

    centerMapOnUserLocation();
}

function renderPins(pins) {
    const pinList = Array.isArray(pins?.data) ? pins.data : [];
    localConsole('warn', `Fetched ${pinList.length} pins from the server`);
    updateSortOptionsFromPins(pinList);

    const selectedFuelType = getSelectedFuelSortValue();
    const isDistanceSelected = selectedFuelType == null;
    const markerColorByPinId = buildMarkerColorByPinId(pinList, selectedFuelType);
    updateMapKey(selectedFuelType, markerColorByPinId);
    // One moment for every station, so their open/closed tags agree.
    const londonNow = getLondonNow();
    lastOpenStatusSignature = getOpenStatusSignature(pins, londonNow);

    const nextIds = new Set(pinList.map(pin => String(pin.id)));

    // Remove markers that are no longer in the latest results.
    markersById.forEach((marker, id) => {
        if (id === 'user-location') return; // never remove the user location marker
        if (id === 'search-location') return; // never remove the search location marker
        if (selectedStationMarkerId === id) return; // keep user-selected station pinned while its info window is open
        if (!nextIds.has(id)) {
            removeMarker(marker);
            markersById.delete(id);

            const infoWindow = infoWindowsById.get(id);
            if (infoWindow) {
                infoWindow.close();
                infoWindowsById.delete(id);
            }
            infoContentById.delete(id);
        }
    });

    const bounds = new google.maps.LatLngBounds();

    pinList.forEach(pin => {
        const id = String(pin.id);
        stationSnapshotsById.set(id, pin);
        const stationName = pin?.name || 'Unnamed Station';
        const safeStationName = escapeHtml(stationName);
        const phoneHtml = pin?.phone && pin?.phone_uri
            ? `<a href="${escapeHtml(pin.phone_uri)}">${escapeHtml(pin.phone)}</a>`
            : (pin?.phone ? escapeHtml(pin.phone) : 'No phone available');
        if (id === 'user-location') return; // never overwrite the user location marker
        const infoContent = `
            <div class="info-window">
                <h3>${safeStationName}</h3>
                ${getStationTagsHtml(pin, londonNow)}
                <p class="distance">${getDistanceHtmlForPin(pin, isDistanceSelected)}</p>
                <div class="prices-header">⛽ Prices:</div>
                ${getPricesTableHtml(pin, selectedFuelType)}
                ${getOpeningHoursHtml(pin, londonNow)}
                <p class="address">📍 Address:<br />${buildAddressLinkHtml(pin)}</p>
                <p class="phone">📞 Telephone:<br />${phoneHtml}</p>
                ${getAmenitiesHtml(pin)}
                <p><button type="button" class="link-button info-window-route-link" data-route-id="${escapeHtml(String(pin.id))}">Show driving route on map</button></p>
            </div>
        `;

        if (markersById.has(id)) {
            // Keep existing marker and update mutable fields.
            const existingMarker = markersById.get(id);
            setMarkerPosition(existingMarker, { lat: pin.lat, lng: pin.lng });
            setMarkerTitle(existingMarker, stationName);
            setMarkerColor(existingMarker, markerColorByPinId.get(id) || MARKER_COLOR_DEFAULT);

            const existingInfoWindow = infoWindowsById.get(id);
            if (existingInfoWindow && infoContentById.get(id) !== infoContent) {
                existingInfoWindow.setContent(infoContent);
                infoContentById.set(id, infoContent);
            }

            bounds.extend(getMarkerPosition(existingMarker));
            return;
        }

        const marker = createMapMarker({
            position: { lat: pin.lat, lng: pin.lng },
            map,
            title: stationName,
            markerShape: 'pin',
            pinOptions: {
                scale: 1,
                background: markerColorByPinId.get(id) || MARKER_COLOR_DEFAULT,
                borderColor: '#ffffff',
                glyphColor: markerColorByPinId.get(id) || MARKER_COLOR_DEFAULT,
            },
        });

        const infoWindow = new google.maps.InfoWindow({
            content: infoContent
        });

        infoWindow.addListener('closeclick', function() {
            updateSelectedLocationListItem(null);
        });

        addMarkerClickListener(marker, function() {
            openStationInfoWindow(id);
        });

        bounds.extend(getMarkerPosition(marker));

        markersById.set(id, marker);
        infoWindowsById.set(id, infoWindow);
        infoContentById.set(id, infoContent);
    });

    // Fit map to show all markers
    //map.fitBounds(bounds);
}

// Create a table of station information in the info div on the right side of the screen, based on the latest pins data from the server
function renderStationInfo(pins) {
    const infoDiv = document.getElementById('location-list');
    const pinList = Array.isArray(pins?.data) ? pins.data : [];
    const sortedPinList = getSortedPinsForSelection(pinList);
    const selectedSnapshot = selectedStationMarkerId ? stationSnapshotsById.get(selectedStationMarkerId) : null;
    const selectedInView = selectedStationMarkerId
        ? sortedPinList.some(pin => String(pin.id) === selectedStationMarkerId)
        : false;
    const pinsForInfoList = selectedSnapshot && !selectedInView
        ? [selectedSnapshot, ...sortedPinList]
        : sortedPinList;
    const selectedFuelType = getSelectedFuelSortValue();
    const isDistanceSelected = selectedFuelType == null;
    const londonNow = getLondonNow();

    announceStationCount(pinsForInfoList.length);

    if (pinsForInfoList.length === 0) {
        infoDiv.innerHTML = '<div class="location-list-placeholder"><p>No stations found in this area.</p></div>';
        return;
    }

    const stationInfoHtml = pinsForInfoList.map(pin => {
        const safeStationName = escapeHtml(pin?.name || 'Unnamed Station');

        return `
        <div class="location-list-item" data-marker-id="${escapeHtml(String(pin.id))}">
            <h3><button type="button" class="station-name-button">${safeStationName}</button></h3>
            ${getStationTagsHtml(pin, londonNow)}
            <p class="distance">${getDistanceHtmlForPin(pin, isDistanceSelected)}</p>
            ${getPricesTableHtml(pin, selectedFuelType)}
            <p><button type="button" class="link-button show-route-link" data-route-id="${escapeHtml(String(pin.id))}">Show driving route on map</button></p>
        </div>
    `;
    }).join('<hr>');

    infoDiv.innerHTML = stationInfoHtml;
    updateSelectedLocationListItem(selectedStationMarkerId);
}

// Tells screen reader users how many stations the list now shows. Setting
// the same text again is not re-announced, so panning without changing the
// count stays quiet.
function announceStationCount(count) {
    const status = document.getElementById('station-count');
    if (!status) {
        return;
    }
    const text = count === 0
        ? 'No stations found in this area.'
        : `${count} ${count === 1 ? 'station' : 'stations'} shown.`;
    if (status.textContent !== text) {
        status.textContent = text;
    }
}

// One listener handles every station in the list, however often it is
// re-rendered: the route button shows a route, anything else in a station
// (its name button included) opens it on the map.
function handleLocationListClick(event) {
    const target = event.target instanceof Element ? event.target : null;

    const routeButton = target?.closest('.show-route-link');
    if (routeButton) {
        event.preventDefault();
        closeInfoPanelForMapInteraction();
        showRouteForStation(routeButton.dataset.routeId);
        return;
    }

    const item = target?.closest('.location-list-item');
    if (item?.dataset.markerId) {
        openStationInfoWindow(item.dataset.markerId);
        closeInfoPanelForMapInteraction();
    }
}

// Function to get the user's current location and center the map on it
function centerMapOnUserLocation() {
    if (isLocatingUser) {
        return;
    }

    setFollowMeMode();
    pendingFollowMeLocationRequest = true;

    if (navigator.geolocation) {
        startLocatingUser();
        localConsole('warn', 'Attempting to get user location via Geolocation API...');
        setLocationInputPlaceholder('Searching for your location, please wait');

        if (userLat !== null && userLng !== null) {
            applyPendingFollowMeLocation(userLat, userLng);
            stopLocatingUser();
            return;
        }

        // 1) Quick cached attempt first, then 2) longer live fix attempt.
        navigator.geolocation.getCurrentPosition((position) => {
            userLat = position.coords.latitude;
            userLng = position.coords.longitude;
            applyPendingFollowMeLocation(userLat, userLng);
            stopLocatingUser();
        }, () => {
            navigator.geolocation.getCurrentPosition((position) => {
                userLat = position.coords.latitude;
                userLng = position.coords.longitude;
                applyPendingFollowMeLocation(userLat, userLng);
                stopLocatingUser();
            }, (error) => {
                logGeolocationError('getCurrentPosition', error);
                stopLocatingUser();
            }, GEOLOCATION_REQUEST_OPTIONS);
        }, GEOLOCATION_CACHED_FIRST_OPTIONS);
    } else {
        stopLocatingUser();
        localConsole('warn', 'Geolocation is not supported by this browser, cannot center map on user location');
        setLocationInputPlaceholder('Enter a location');
    }
}

setInterval(refreshOpenStatuses, OPEN_STATUS_REFRESH_MS);
document.addEventListener('visibilitychange', refreshOpenStatuses);

document.addEventListener('DOMContentLoaded', function() {
    document.getElementById('location-list')?.addEventListener('click', handleLocationListClick);

    document.addEventListener('click', event => {
        const routeLink = event.target?.closest?.('.info-window-route-link');
        if (!routeLink) {
            return;
        }

        event.preventDefault();
        event.stopPropagation();

        const routeId = routeLink.getAttribute('data-route-id');
        if (routeId) {
            showRouteForStation(routeId);
        }
    });

    updateFollowMeUI();
    initInfoPanelControls();
});

