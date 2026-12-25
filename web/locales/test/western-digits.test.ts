// Western digits in every language (western-digits.ts): Intl's Arabic default (٠١٢) is replaced
// by 0-9 unless the caller asks for a numbering system itself. The shim changes globals, so it has
// this test file (its own process under node --test) to itself.
import assert from 'node:assert/strict';
import { test } from 'node:test';

import { vdWesternDigits } from '../western-digits.ts';

vdWesternDigits();
vdWesternDigits(); // a second call changes nothing

const eastern = /[٠-٩۰-۹]/;
const day = new Date(Date.UTC(2026, 11, 25, 13, 5));

test('Arabic dates, times, numbers and relative times use 0-9', () => {
    const texts = [
        new Intl.DateTimeFormat('ar-SA', { timeZone: 'UTC' }).format(day),
        Intl.DateTimeFormat('ar', { hour: 'numeric', minute: '2-digit', timeZone: 'UTC' }).format(day),
        new Intl.NumberFormat('ar-SA').format(1234.5),
        new Intl.RelativeTimeFormat('ar-SA').format(-3, 'day'),
        (1536).toLocaleString('ar-SA'),
        day.toLocaleString('ar-SA', { timeZone: 'UTC' }),
        day.toLocaleDateString('ar', { timeZone: 'UTC' }),
        day.toLocaleTimeString('ar-EG', { timeZone: 'UTC' }),
        new Intl.DateTimeFormat('ar-SA-u-ca-islamic-umalqura', { day: 'numeric', month: 'long', timeZone: 'UTC' }).format(day),
    ];
    for (const t of texts) {
        assert.doesNotMatch(t, eastern, t);
        assert.match(t, /[0-9]/, t);
    }
    assert.equal(new Intl.DateTimeFormat('ar-SA', { hour: 'numeric', minute: '2-digit', hourCycle: 'h23', timeZone: 'UTC' }).format(day), '13:05');
});

test('a numbering system the caller asks for is kept', () => {
    assert.match(new Intl.NumberFormat('ar-SA-u-nu-arab').format(12), eastern);
    assert.match(new Intl.NumberFormat('ar', { numberingSystem: 'arab' }).format(12), eastern);
    assert.match(new Intl.DateTimeFormat(new Intl.Locale('ar', { numberingSystem: 'arab' })).format(day), eastern);
    assert.match((12).toLocaleString('ar', { numberingSystem: 'arab' }), eastern);
});

test('English is unchanged and the constructors still behave like Intl', () => {
    assert.equal(new Intl.NumberFormat('en-US').format(1234.5), '1,234.5');
    assert.ok(new Intl.DateTimeFormat('ar') instanceof Intl.DateTimeFormat);
    assert.equal(Intl.DateTimeFormat.name, 'DateTimeFormat');
    assert.deepEqual(Intl.NumberFormat.supportedLocalesOf(['ar-SA']), ['ar-SA']);
    assert.equal(new Intl.DateTimeFormat('ar-SA').resolvedOptions().numberingSystem, 'latn');
});
