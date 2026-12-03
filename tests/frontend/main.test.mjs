// Tests for the station details logic in static/main.js: opening hours, price
// age, price ranking and HTML escaping. Run with `make test-js` or
// `node --test 'tests/frontend/*.test.mjs'` (Node 22 or later, no packages needed).
//
// main.js is a browser script, not a module, so it is run in a sandbox with
// just enough of window and document stubbed for it to load. Google Maps is
// never loaded, so only functions that do not touch the map are tested.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import vm from 'node:vm';

const MAIN_JS = new URL('../../static/main.js', import.meta.url);

function loadMainJs({ sortValue = 'distance' } = {}) {
    const element = () => ({
        addEventListener() {},
        setAttribute() {},
        classList: { add() {}, remove() {}, toggle() {} },
        style: {},
    });
    const sandbox = {
        window: {
            location: { hostname: 'test', origin: 'http://test' },
            matchMedia: () => ({ matches: false, addEventListener() {} }),
            addEventListener() {},
        },
        document: {
            hidden: false,
            body: element(),
            addEventListener() {},
            querySelector: () => null,
            getElementById: id => (id === 'sort-options' ? { value: sortValue } : null),
        },
        localStorage: { getItem: () => null, setItem() {} },
        navigator: {},
        console,
        setTimeout,
        clearTimeout,
        setInterval: () => 0,
        URL,
        Intl,
    };
    vm.createContext(sandbox);
    vm.runInContext(readFileSync(MAIN_JS, 'utf8'), sandbox, { filename: 'main.js' });
    // Top-level function declarations become properties of the sandbox;
    // constants do not, so expose the ones the tests need.
    vm.runInContext(
        'globalThis.colors = { cheapest: MARKER_COLOR_CHEAPEST, medium: MARKER_COLOR_MEDIUM, expensive: MARKER_COLOR_EXPENSIVE, stale: MARKER_COLOR_STALE };',
        sandbox,
    );
    return sandbox;
}

const app = loadMainJs();
const DAY_MS = 24 * 60 * 60 * 1000;
const daysAgo = (days, now = Date.now()) => new Date(now - days * DAY_MS).toISOString();
// Results are built inside the sandbox, so compare them as plain JSON.
const plain = value => JSON.parse(JSON.stringify(value));

test('getOpenStatus follows the usual hours', () => {
    const hours = { days: ['06:00-22:00', '06:00-22:00', '06:00-22:00', '06:00-22:00', '06:00-02:00', '24h', 'closed'] };
    const status = (day, minutes) => plain(app.getOpenStatus(hours, { day, minutes }));

    assert.deepEqual(status(0, 5 * 60), { isOpen: false, text: 'Closed, opens at 06:00' });
    assert.deepEqual(status(0, 10 * 60), { isOpen: true, text: 'Open until 22:00' });
    assert.deepEqual(status(0, 22 * 60 + 30), { isOpen: false, text: 'Closed for the day' });
    assert.deepEqual(status(4, 23 * 60 + 50), { isOpen: true, text: 'Open until 02:00' });
    // Friday's hours run past midnight into Saturday.
    assert.deepEqual(status(5, 60), { isOpen: true, text: 'Open until 02:00' });
    assert.deepEqual(status(5, 3 * 60), { isOpen: true, text: 'Open 24 hours' });
    assert.deepEqual(status(6, 12 * 60), { isOpen: false, text: 'Closed today' });
});

test('getOpenStatus does not say a station closes at midnight when it stays open', () => {
    const status = (days, day, minutes) => plain(app.getOpenStatus({ days }, { day, minutes }))?.text;
    const week = (monday, tuesday) => [monday, tuesday, 'closed', 'closed', 'closed', 'closed', 'closed'];

    assert.equal(status(week('06:00-24:00', '06:00-22:00'), 0, 23 * 60), 'Open until midnight');
    assert.equal(status(week('06:00-24:00', '24h'), 0, 23 * 60), 'Open overnight');
    assert.equal(status(week('06:00-24:00', '00:00-02:00'), 0, 23 * 60), 'Open until 02:00');
    assert.equal(status(week('06:00-24:00', '00:00-02:00'), 1, 60), 'Open until 02:00');
});

test('getOpenStatus returns null when the hours are unknown', () => {
    const now = { day: 2, minutes: 600 };
    assert.equal(app.getOpenStatus({ days: Array(7).fill('') }, now), null);
    assert.equal(app.getOpenStatus(undefined, now), null);
    assert.equal(app.getOpenStatus({ days: ['24h'] }, now), null);
    assert.equal(app.getOpenStatus({ days: Array(7).fill('24h') }, null), null);
});

test('formatHoursSpec', () => {
    assert.equal(app.formatHoursSpec('06:00-24:00'), '06:00 to midnight');
    assert.equal(app.formatHoursSpec('22:00-02:00'), '22:00 to 02:00');
    assert.equal(app.formatHoursSpec('24h'), 'Open 24 hours');
    assert.equal(app.formatHoursSpec('closed'), 'Closed');
    assert.equal(app.formatHoursSpec(''), 'Not given');
    assert.equal(app.formatHoursSpec('<b>'), 'Not given');
});

test('getLondonNow uses UK time, Monday first', () => {
    // 2026-07-06 is a Monday: 23:30 UTC is 00:30 on Tuesday in summer time.
    assert.deepEqual(plain(app.getLondonNow(new Date('2026-07-06T23:30:00Z'))), { day: 1, minutes: 30 });
    // 2026-01-05 is a Monday: in winter UK time is UTC.
    assert.deepEqual(plain(app.getLondonNow(new Date('2026-01-05T23:30:00Z'))), { day: 0, minutes: 23 * 60 + 30 });
});

test('getPriceUpdatedInfo and isPriceStale', () => {
    const now = Date.parse('2026-04-14T12:00:00Z');
    const info = iso => {
        const result = app.getPriceUpdatedInfo(iso, now);
        return result && [result.text, result.isStale];
    };

    assert.deepEqual(info('2026-04-14T11:59:40Z'), ['just now', false]);
    assert.deepEqual(info('2026-04-14T11:30:00Z'), ['30 minutes ago', false]);
    assert.deepEqual(info('2026-04-14T07:00:00Z'), ['5 hours ago', false]);
    assert.deepEqual(info('2026-04-13T10:00:00Z'), ['yesterday', false]);
    assert.deepEqual(info('2026-04-10T12:00:00Z'), ['4 days ago', false]);
    assert.deepEqual(info('2026-03-15T12:00:00Z'), ['30 days ago', true]);
    assert.deepEqual(info('2026-01-01T00:00:00Z'), ['3 months ago', true]);
    assert.deepEqual(info('2026-04-15T00:00:00Z'), ['just now', false]); // clock skew: in the future
    assert.equal(info(''), null);
    assert.equal(info('nope'), null);
    assert.equal(info(undefined), null);

    assert.equal(app.isPriceStale(daysAgo(29.9, now), now), false);
    assert.equal(app.isPriceStale(daysAgo(30, now), now), true);
    assert.equal(app.isPriceStale(undefined, now), false);
});

test('out-of-date prices are not ranked against up-to-date ones', () => {
    const ranked = loadMainJs({ sortValue: 'E10' });
    const { colors } = ranked;
    const pin = (id, price, days, name = id) => ({
        id,
        name,
        prices: price == null ? [] : [{ fuel_type: 'E10', price, ...(days == null ? {} : { updated_at: daysAgo(days) }) }],
    });
    const pins = [
        pin('a', 150, 1), pin('b', 140, 40), pin('c', 155, 2), pin('d', 160, 3),
        pin('e', null, null, 'Zed'), pin('f', 145, null), pin('g', 135, 31), pin('h', null, null, 'Abe'),
    ];

    const colorById = ranked.buildMarkerColorByPinId(pins, 'E10');
    assert.deepEqual(
        ['a', 'b', 'c', 'd', 'e', 'f', 'g', 'h'].map(id => colorById.get(id)),
        [colors.cheapest, colors.stale, colors.medium, colors.expensive, colors.expensive, colors.cheapest, colors.stale, colors.expensive],
    );
    assert.deepEqual(
        plain(ranked.getSortedPinsForSelection(pins).map(p => p.id)),
        ['f', 'a', 'c', 'd', 'g', 'b', 'h', 'e'],
    );

    const onlyStale = ranked.buildMarkerColorByPinId([pin('x', 140, 40), pin('y', null, null)], 'E10');
    assert.deepEqual([onlyStale.get('x'), onlyStale.get('y')], [colors.stale, colors.expensive]);
});

test('station details HTML escapes values from the server', () => {
    const now = { day: 0, minutes: 600 };
    const pin = {
        name: 'x',
        motorway: true,
        supermarket: true,
        amenities: ['car_wash', '<script>alert(1)</script>', 'lpg_pumps'],
        opening_hours: { days: Array(7).fill('24h'), bank_holiday: '<img src=x onerror=alert(1)>' },
        prices: [{ fuel_type: 'E10', price: 150.9, updated_at: '"><img src=x onerror=alert(1)>' }],
    };
    const html = app.getStationTagsHtml(pin, now)
        + app.getOpeningHoursHtml(pin, now)
        + app.getAmenitiesHtml(pin)
        + app.getPricesTableHtml(pin, null);

    assert.doesNotMatch(html, /<script|<img/);
    assert.match(app.getAmenitiesHtml(pin), /Car wash, LPG/);
    assert.equal((app.getStationTagsHtml(pin, now).match(/class="tag/g) || []).length, 3);
    assert.equal(app.getStationTagsHtml({}, now) + app.getOpeningHoursHtml({}, now) + app.getAmenitiesHtml({}), '');
});

test('getOpenStatusSignature changes only when a tag would read differently', () => {
    const pins = { data: [{ opening_hours: { days: Array(7).fill('06:00-22:00') } }, { opening_hours: null }] };
    const at = minutes => app.getOpenStatusSignature(pins, { day: 0, minutes });

    assert.equal(at(10 * 60), at(11 * 60));
    assert.notEqual(at(10 * 60), at(22 * 60 + 1));
    assert.equal(app.getOpenStatusSignature(null), '');
});
