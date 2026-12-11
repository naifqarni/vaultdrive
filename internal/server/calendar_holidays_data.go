package server

import (
	calar "github.com/rickar/cal/v2/ar"
	calat "github.com/rickar/cal/v2/at"
	calbe "github.com/rickar/cal/v2/be"
	calbg "github.com/rickar/cal/v2/bg"
	calbj "github.com/rickar/cal/v2/bj"
	calbr "github.com/rickar/cal/v2/br"
	calca "github.com/rickar/cal/v2/ca"
	calch "github.com/rickar/cal/v2/ch"
	calcy "github.com/rickar/cal/v2/cy"
	calcz "github.com/rickar/cal/v2/cz"
	calde "github.com/rickar/cal/v2/de"
	caldk "github.com/rickar/cal/v2/dk"
	calee "github.com/rickar/cal/v2/ee"
	cales "github.com/rickar/cal/v2/es"
	calfi "github.com/rickar/cal/v2/fi"
	calfr "github.com/rickar/cal/v2/fr"
	calgb "github.com/rickar/cal/v2/gb"
	calgr "github.com/rickar/cal/v2/gr"
	calhr "github.com/rickar/cal/v2/hr"
	calhu "github.com/rickar/cal/v2/hu"
	calid "github.com/rickar/cal/v2/id"
	calie "github.com/rickar/cal/v2/ie"
	calis "github.com/rickar/cal/v2/is"
	calit "github.com/rickar/cal/v2/it"
	caljp "github.com/rickar/cal/v2/jp"
	calke "github.com/rickar/cal/v2/ke"
	callt "github.com/rickar/cal/v2/lt"
	callu "github.com/rickar/cal/v2/lu"
	callv "github.com/rickar/cal/v2/lv"
	calmt "github.com/rickar/cal/v2/mt"
	calmw "github.com/rickar/cal/v2/mw"
	calmx "github.com/rickar/cal/v2/mx"
	calnc "github.com/rickar/cal/v2/nc"
	calnl "github.com/rickar/cal/v2/nl"
	calno "github.com/rickar/cal/v2/no"
	calnz "github.com/rickar/cal/v2/nz"
	calpl "github.com/rickar/cal/v2/pl"
	calpt "github.com/rickar/cal/v2/pt"
	calro "github.com/rickar/cal/v2/ro"
	calrs "github.com/rickar/cal/v2/rs"
	calru "github.com/rickar/cal/v2/ru"
	calse "github.com/rickar/cal/v2/se"
	calsi "github.com/rickar/cal/v2/si"
	calsk "github.com/rickar/cal/v2/sk"
	calth "github.com/rickar/cal/v2/th"
	calua "github.com/rickar/cal/v2/ua"
	calus "github.com/rickar/cal/v2/us"
	calza "github.com/rickar/cal/v2/za"
)

// holidayCountries are the countries whose public holidays the holidays
// directory offers, from github.com/rickar/cal (names in each country's own
// language, as that library gives them), and Saudi Arabia, computed here
// (calendar_holidays.go). Timezones are the zones the app uses to suggest
// a country.
var holidayCountries = append([]holidayCountry{
	{Code: "AR", Country: "Argentina", Language: "Español", LanguageCode: "es", Timezones: []string{"America/Argentina/Buenos_Aires"}, Holidays: listHolidays(calar.Holidays)},
	{Code: "AT", Country: "Austria", Language: "Deutsch", LanguageCode: "de", Timezones: []string{"Europe/Vienna"}, Holidays: listHolidays(calat.Holidays)},
	{Code: "BE", Country: "Belgium", Language: "Nederlands", LanguageCode: "nl", Timezones: []string{"Europe/Brussels"}, Holidays: listHolidays(calbe.Holidays)},
	{Code: "BG", Country: "Bulgaria", Language: "Български", LanguageCode: "bg", Timezones: []string{"Europe/Sofia"}, Holidays: listHolidays(calbg.Holidays)},
	{Code: "BJ", Country: "Benin", Language: "Français", LanguageCode: "fr", Timezones: []string{"Africa/Porto-Novo"}, Holidays: listHolidays(calbj.Holidays)},
	{Code: "BR", Country: "Brazil", Language: "Português", LanguageCode: "pt", Timezones: []string{"America/Sao_Paulo", "America/Manaus", "America/Fortaleza", "America/Recife", "America/Bahia", "America/Belem", "America/Cuiaba", "America/Campo_Grande", "America/Porto_Velho", "America/Boa_Vista", "America/Rio_Branco", "America/Noronha"}, Holidays: listHolidays(calbr.Holidays)},
	{Code: "CA", Country: "Canada", Language: "English", LanguageCode: "en", Timezones: []string{"America/Toronto", "America/Vancouver", "America/Edmonton", "America/Winnipeg", "America/Halifax", "America/St_Johns", "America/Regina"}, Holidays: listHolidays(calca.Holidays)},
	{Code: "CH", Country: "Switzerland", Language: "Deutsch", LanguageCode: "de", Timezones: []string{"Europe/Zurich"}, Holidays: listHolidays(calch.Holidays)},
	{Code: "CY", Country: "Cyprus", Language: "Ελληνικά", LanguageCode: "el", Timezones: []string{"Asia/Nicosia"}, Holidays: listHolidays(calcy.Holidays)},
	{Code: "CZ", Country: "Czechia", Language: "Čeština", LanguageCode: "cs", Timezones: []string{"Europe/Prague"}, Holidays: listHolidays(calcz.Holidays)},
	{Code: "DE", Country: "Germany", Language: "Deutsch", LanguageCode: "de", Timezones: []string{"Europe/Berlin"}, Holidays: listHolidays(calde.Holidays)},
	{Code: "DK", Country: "Denmark", Language: "Dansk", LanguageCode: "da", Timezones: []string{"Europe/Copenhagen"}, Holidays: listHolidays(caldk.Holidays)},
	{Code: "EE", Country: "Estonia", Language: "Eesti", LanguageCode: "et", Timezones: []string{"Europe/Tallinn"}, Holidays: listHolidays(calee.Holidays)},
	{Code: "ES", Country: "Spain", Language: "Español", LanguageCode: "es", Timezones: []string{"Europe/Madrid", "Atlantic/Canary"}, Holidays: listHolidays(cales.Holidays)},
	{Code: "FI", Country: "Finland", Language: "Suomi", LanguageCode: "fi", Timezones: []string{"Europe/Helsinki"}, Holidays: listHolidays(calfi.Holidays)},
	{Code: "FR", Country: "France", Language: "Français", LanguageCode: "fr", Timezones: []string{"Europe/Paris"}, Holidays: listHolidays(calfr.Holidays)},
	{Code: "GB", Country: "United Kingdom", Language: "English", LanguageCode: "en", Timezones: []string{"Europe/London"}, Holidays: listHolidays(calgb.Holidays)},
	{Code: "GR", Country: "Greece", Language: "Ελληνικά", LanguageCode: "el", Timezones: []string{"Europe/Athens"}, Holidays: listHolidays(calgr.Holidays)},
	{Code: "HR", Country: "Croatia", Language: "Hrvatski", LanguageCode: "hr", Timezones: []string{"Europe/Zagreb"}, Holidays: listHolidays(calhr.Holidays)},
	{Code: "HU", Country: "Hungary", Language: "Magyar", LanguageCode: "hu", Timezones: []string{"Europe/Budapest"}, Holidays: listHolidays(calhu.Holidays)},
	{Code: "ID", Country: "Indonesia", Language: "Bahasa Indonesia", LanguageCode: "id", Timezones: []string{"Asia/Jakarta", "Asia/Makassar", "Asia/Jayapura", "Asia/Pontianak"}, Holidays: listHolidays(calid.Holidays)},
	{Code: "IE", Country: "Ireland", Language: "English", LanguageCode: "en", Timezones: []string{"Europe/Dublin"}, Holidays: listHolidays(calie.Holidays)},
	{Code: "IS", Country: "Iceland", Language: "Íslenska", LanguageCode: "is", Timezones: []string{"Atlantic/Reykjavik"}, Holidays: listHolidays(calis.Holidays)},
	{Code: "IT", Country: "Italy", Language: "Italiano", LanguageCode: "it", Timezones: []string{"Europe/Rome"}, Holidays: listHolidays(calit.Holidays)},
	{Code: "JP", Country: "Japan", Language: "English", LanguageCode: "en", Timezones: []string{"Asia/Tokyo"}, Holidays: listHolidays(caljp.Holidays)},
	{Code: "KE", Country: "Kenya", Language: "English", LanguageCode: "en", Timezones: []string{"Africa/Nairobi"}, Holidays: listHolidays(calke.Holidays)},
	{Code: "LT", Country: "Lithuania", Language: "Lietuvių", LanguageCode: "lt", Timezones: []string{"Europe/Vilnius"}, Holidays: listHolidays(callt.Holidays)},
	{Code: "LU", Country: "Luxembourg", Language: "Lëtzebuergesch", LanguageCode: "lb", Timezones: []string{"Europe/Luxembourg"}, Holidays: listHolidays(callu.Holidays)},
	{Code: "LV", Country: "Latvia", Language: "Latviešu", LanguageCode: "lv", Timezones: []string{"Europe/Riga"}, Holidays: listHolidays(callv.Holidays)},
	{Code: "MT", Country: "Malta", Language: "Malti", LanguageCode: "mt", Timezones: []string{"Europe/Malta"}, Holidays: listHolidays(calmt.Holidays)},
	{Code: "MW", Country: "Malawi", Language: "English", LanguageCode: "en", Timezones: []string{"Africa/Blantyre"}, Holidays: listHolidays(calmw.Holidays)},
	{Code: "MX", Country: "Mexico", Language: "English", LanguageCode: "en", Timezones: []string{"America/Mexico_City", "America/Cancun", "America/Monterrey", "America/Tijuana", "America/Hermosillo", "America/Mazatlan", "America/Chihuahua"}, Holidays: listHolidays(calmx.Holidays)},
	{Code: "NC", Country: "New Caledonia", Language: "Français", LanguageCode: "fr", Timezones: []string{"Pacific/Noumea"}, Holidays: listHolidays(calnc.Holidays)},
	{Code: "NL", Country: "Netherlands", Language: "Nederlands", LanguageCode: "nl", Timezones: []string{"Europe/Amsterdam"}, Holidays: listHolidays(calnl.Holidays)},
	{Code: "NO", Country: "Norway", Language: "Norsk", LanguageCode: "no", Timezones: []string{"Europe/Oslo"}, Holidays: listHolidays(calno.Holidays)},
	{Code: "NZ", Country: "New Zealand", Language: "English", LanguageCode: "en", Timezones: []string{"Pacific/Auckland", "Pacific/Chatham"}, Holidays: listHolidays(calnz.Holidays)},
	{Code: "PL", Country: "Poland", Language: "Polski", LanguageCode: "pl", Timezones: []string{"Europe/Warsaw"}, Holidays: listHolidays(calpl.Holidays)},
	{Code: "PT", Country: "Portugal", Language: "Português", LanguageCode: "pt", Timezones: []string{"Europe/Lisbon", "Atlantic/Madeira", "Atlantic/Azores"}, Holidays: listHolidays(calpt.Holidays)},
	{Code: "RO", Country: "Romania", Language: "Română", LanguageCode: "ro", Timezones: []string{"Europe/Bucharest"}, Holidays: listHolidays(calro.Holidays)},
	{Code: "RS", Country: "Serbia", Language: "Srpski", LanguageCode: "sr", Timezones: []string{"Europe/Belgrade"}, Holidays: listHolidays(calrs.Holidays)},
	{Code: "RU", Country: "Russia", Language: "Русский", LanguageCode: "ru", Timezones: []string{"Europe/Moscow", "Asia/Yekaterinburg", "Asia/Novosibirsk", "Asia/Krasnoyarsk", "Asia/Irkutsk", "Asia/Vladivostok", "Europe/Samara", "Asia/Omsk", "Asia/Yakutsk", "Asia/Magadan", "Asia/Kamchatka", "Europe/Kaliningrad"}, Holidays: listHolidays(calru.Holidays)},
	{Code: "SE", Country: "Sweden", Language: "Svenska", LanguageCode: "sv", Timezones: []string{"Europe/Stockholm"}, Holidays: listHolidays(calse.Holidays)},
	{Code: "SI", Country: "Slovenia", Language: "Slovenščina", LanguageCode: "sl", Timezones: []string{"Europe/Ljubljana"}, Holidays: listHolidays(calsi.Holidays)},
	{Code: "SK", Country: "Slovakia", Language: "Slovenčina", LanguageCode: "sk", Timezones: []string{"Europe/Bratislava"}, Holidays: listHolidays(calsk.Holidays)},
	{Code: "TH", Country: "Thailand", Language: "ไทย", LanguageCode: "th", Timezones: []string{"Asia/Bangkok"}, Holidays: listHolidays(calth.Holidays)},
	{Code: "UA", Country: "Ukraine", Language: "Українська", LanguageCode: "uk", Timezones: []string{"Europe/Kyiv", "Europe/Kiev"}, Holidays: listHolidays(calua.Holidays)},
	{Code: "US", Country: "United States", Language: "English", LanguageCode: "en", Timezones: []string{"America/New_York", "America/Chicago", "America/Denver", "America/Los_Angeles", "America/Phoenix", "America/Anchorage", "Pacific/Honolulu", "America/Detroit", "America/Indiana/Indianapolis", "America/Boise"}, Holidays: listHolidays(calus.Holidays)},
	{Code: "ZA", Country: "South Africa", Language: "English", LanguageCode: "en", Timezones: []string{"Africa/Johannesburg"}, Holidays: listHolidays(calza.Holidays)},
}, saudiHolidays...)
