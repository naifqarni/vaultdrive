package server

import (
	"fmt"
	"strings"
	"time"
)

// The text of the server's emails, in English and Arabic (mail_lang.go
// picks the language). Each function returns the subject and the plain-text
// body; internal/mail adds a right-to-left HTML part to an Arabic one.
//
// The Arabic is Modern Standard Arabic, addressed to the reader in the
// masculine singular, as Arabic interfaces do (and as the Account app's
// Arabic does). Names and addresses from outside, which may be in Latin
// letters, never start a paragraph: a mail app lays a paragraph out by its
// first letter, so an Arabic paragraph that starts with an address would be
// laid out left to right.

// arMonths are the month names used in Saudi Arabia and most of the Arab
// world for the Gregorian calendar.
var arMonths = [...]string{"يناير", "فبراير", "مارس", "أبريل", "مايو", "يونيو", "يوليو", "أغسطس", "سبتمبر", "أكتوبر", "نوفمبر", "ديسمبر"}

// mailDate is a day, such as "2 January 2006" or "2 يناير 2006".
func mailDate(lang string, t time.Time) string {
	t = t.UTC()
	if lang == langArabic {
		return fmt.Sprintf("%d %s %d", t.Day(), arMonths[t.Month()-1], t.Year())
	}
	return t.Format("2 January 2006")
}

// mailDateTime is a day and time in UTC.
func mailDateTime(lang string, t time.Time) string {
	t = t.UTC()
	if lang == langArabic {
		return mailDate(lang, t) + "، الساعة " + t.Format("15:04") + " بتوقيت UTC"
	}
	return t.Format("2 January 2006, 15:04 UTC")
}

// quoteName quotes an organization or calendar name for a sentence: "Acme"
// in English, «Acme» in Arabic. Line breaks are taken out.
func quoteName(lang, name string) string {
	name = strings.TrimSpace(strings.NewReplacer("\r", " ", "\n", " ").Replace(name))
	if lang == langArabic {
		return "«" + name + "»"
	}
	return fmt.Sprintf("%q", name)
}

// orgJoinMail invites someone to an organization (org_member_invite.go).
// org is the organization's name, "" when it has none.
func orgJoinMail(lang, brand, inviter, org, link, invitee string) (subject, body string) {
	if lang == langArabic {
		o := "مؤسسة"
		if org != "" {
			o = quoteName(lang, org)
		}
		return fmt.Sprintf("دعوة للانضمام إلى %s على %s", o, brand), fmt.Sprintf(
			`دعاك %[1]s للانضمام إلى %[2]s على %[3]s.

اختر كلمة المرور من هنا لتفعيل حسابك:

%[4]s

يعمل الرابط لمدة 7 أيام. حسابك هو %[5]s، وتسجّل الدخول بعنوان البريد الإلكتروني هذا.

إذا لم تكن تتوقع هذه الدعوة، فيمكنك تجاهل هذه الرسالة.
`, inviter, o, brand, link, invitee)
	}
	o := "an organization"
	if org != "" {
		o = quoteName(lang, org)
	}
	return fmt.Sprintf("You are invited to join %s on %s", o, brand), fmt.Sprintf(
		`%s invited you to join %s on %s.

Choose your password here to activate your account:

%s

The link works for 7 days. Your account is %s, and you sign in with this email address.

If you did not expect this invitation, you can ignore this email.
`, inviter, o, brand, link, invitee)
}

// orgAdminJoinMail asks a new organization's first administrator to choose
// a password (operator_org_create.go).
func orgAdminJoinMail(lang, brand, org, link, email string) (subject, body string) {
	o := quoteName(lang, org)
	if lang == langArabic {
		return fmt.Sprintf("إعداد %s على %s", o, brand), fmt.Sprintf(
			`أُنشئت لك مؤسسة باسم %[1]s على %[2]s، وأنت مسؤولها.

اختر كلمة المرور من هنا لتفعيل حسابك:

%[3]s

يعمل الرابط لمدة 7 أيام. حسابك هو %[4]s، وتسجّل الدخول بعنوان البريد الإلكتروني هذا.

بعد ذلك، افتح الإعدادات ثم «دعم تعدد المستخدمين» وفعّله: يُنشئ ذلك مفتاح التشفير الخاص بمؤسستك في متصفحك، وبعدها يمكنك إضافة المستخدمين.

إذا كانت مؤسستك تسجّل الدخول عبر نظام الدخول الموحد الخاص بها، فاستخدمه من الآن فصاعدًا. تبقى كلمة المرور التي تختارها هنا كلمة مرور احتياطية تفتح مفاتيحك في متصفح جديد.

إذا لم تكن تتوقع هذا، فيمكنك تجاهل هذه الرسالة.
`, o, brand, link, email)
	}
	return fmt.Sprintf("Set up %s on %s", o, brand), fmt.Sprintf(
		`An organization, %s, was created for you on %s, and you are its administrator.

Choose your password here to activate your account:

%s

The link works for 7 days. Your account is %s, and you sign in with this email address.

After that, open Settings, Multi-user support, and enable it: it makes your organization's encryption key in your browser. Then you can add your users.

If your organization signs in through its own company sign-in, use it from then on. The password you choose here stays as your backup password, which unlocks your keys on a new browser.

If you did not expect this, you can ignore this email.
`, o, brand, link, email)
}

// orgDeletionMail tells an organization's owners when it will be deleted
// (operator_org_offboard.go).
func orgDeletionMail(lang, brand, org string, at time.Time) (subject, body string) {
	o := quoteName(lang, org)
	day := mailDateTime(lang, at)
	if lang == langArabic {
		return fmt.Sprintf("سيُحذف %s من %s في %s", o, brand, day), fmt.Sprintf(
			`عُلّقت المؤسسة %[1]s على %[2]s، ومن المقرر حذفها في %[3]s.

عندها يُحذف مستخدموها وملفاتهم وكل ما تحتفظ به نهائيًا.

إذا احتجت إلى نسخة من بيانات مؤسستك، أو إلى مزيد من الوقت، فتواصل مع الجهة التي تدير %[2]s قبل ذلك التاريخ.
`, o, brand, day)
	}
	return fmt.Sprintf("%s will be deleted from %s on %s", o, brand, day), fmt.Sprintf(
		`The organization %s on %s has been suspended and is scheduled to be deleted on %s.

Then its users, their files and everything else it keeps are deleted for good.

If you need a copy of your organization's data, or more time, contact whoever runs %s before that date.
`, o, brand, day, brand)
}

// reminderMail is an administrator's reminder to a member (org_remind.go).
// org is the organization's name, "" when it has none.
type reminderMail func(lang, brand, org, link string) (subject, body string)

func reminder2FAMail(lang, brand, org, link string) (string, string) {
	if lang == langArabic {
		o := "مؤسستك"
		if org != "" {
			o = quoteName(lang, org)
		}
		return fmt.Sprintf("فعّل المصادقة الثنائية لحسابك على %s", brand), fmt.Sprintf(
			`يطلب منك أحد مسؤولي %s تفعيل المصادقة الثنائية.

معها يحتاج تسجيل الدخول إلى رمز من هاتفك أو مفتاح أمان إضافةً إلى كلمة المرور، فلا تكفي كلمة مرور مسروقة وحدها لفتح حسابك.

فعّلها من إعدادات حسابك، ضمن «الحساب وكلمة المرور»:

%s
`, o, link)
	}
	o := "your organization"
	if org != "" {
		o = org
	}
	return fmt.Sprintf("Set up two-factor authentication for your %s account", brand), fmt.Sprintf(
		`An administrator of %s asks you to set up two-factor authentication.

With it, signing in needs a code from your phone or a security key as well as your password, so a stolen password alone does not open your account.

Set it up in your account settings, under "Account and password":

%s
`, o, link)
}

func reminderRecoveryMail(lang, brand, org, link string) (string, string) {
	if lang == langArabic {
		o := "مؤسستك"
		if org != "" {
			o = quoteName(lang, org)
		}
		return fmt.Sprintf("أعدّ طريقة لاستعادة حسابك على %s", brand), fmt.Sprintf(
			`يطلب منك أحد مسؤولي %s إعداد طريقة لاستعادة حسابك.

ملفاتك مشفرة بمفاتيح لا يملكها أحد سواك. إذا نسيت كلمة المرور ولم تكن لديك عبارة استعادة أو ملف استعادة، فلن يمكن قراءتها مرة أخرى، ولا حتى من قِبل المسؤول.

أعدّ إحداهما من إعدادات حسابك، ضمن «الاستعادة»:

%s
`, o, link)
	}
	o := "your organization"
	if org != "" {
		o = org
	}
	return fmt.Sprintf("Set up a way to recover your %s account", brand), fmt.Sprintf(
		`An administrator of %s asks you to set up a way to recover your account.

Your files are encrypted with keys only you hold. If you forget your password and have no recovery phrase or recovery file, they cannot be read again, not even by an administrator.

Set one up in your account settings, under "Recovery":

%s
`, o, link)
}

// activityLine is one entry of an activity digest: who, what, when.
type activityLine struct {
	who, what string
	at        time.Time
}

// activityMail is an activity digest (activity_mail.go). who is "" for
// someone with a public link; link is the Activity page, "" when the server
// has no public address.
func activityMail(lang, brand string, lines []activityLine, more bool, link string) (subject, body string) {
	var b strings.Builder
	n := len(lines)
	if lang == langArabic {
		fmt.Fprintf(&b, "إليك ما حدث في مساحتك على %s:\n\n", brand)
		for _, l := range lines {
			who := l.who
			if who == "" {
				who = "شخص لديه رابط عام"
			}
			fmt.Fprintf(&b, "- قام %s %s (%d %s، %s بتوقيت UTC)\n", who, l.what, l.at.UTC().Day(), arMonths[l.at.UTC().Month()-1], l.at.UTC().Format("15:04"))
		}
		if more {
			b.WriteString("- والمزيد\n")
		}
		b.WriteString("\nأسماء الملفات والمجلدات مشفرة تشفيرًا تامًا بين الطرفين، لذا لا تظهر في هذه الرسالة. اطّلع عليها في التطبيق:\n\n")
		if link != "" {
			b.WriteString(link + "\n\n")
		}
		b.WriteString("تصلك هذه الرسالة لأنك فعّلت رسائل النشاط. يمكنك تغييرها أو إيقافها من صفحة «النشاط»، ضمن الإعدادات.\n")
		switch {
		case n == 1:
			subject = fmt.Sprintf("نشاط جديد في مساحتك على %s", brand)
		case n == 2:
			subject = fmt.Sprintf("نشاطان جديدان في مساحتك على %s", brand)
		case n <= 10:
			subject = fmt.Sprintf("%d أنشطة جديدة في مساحتك على %s", n, brand)
		default:
			subject = fmt.Sprintf("%d نشاطًا جديدًا في مساحتك على %s", n, brand)
		}
		return subject, b.String()
	}
	fmt.Fprintf(&b, "Here is what happened in your %s drive:\n\n", brand)
	for _, l := range lines {
		who := l.who
		if who == "" {
			who = "Someone with a public link"
		}
		fmt.Fprintf(&b, "- %s %s (%s)\n", who, l.what, l.at.UTC().Format("Jan 2, 15:04 UTC"))
	}
	if more {
		b.WriteString("- and more\n")
	}
	b.WriteString("\nFile and folder names are end-to-end encrypted, so they are not in this email. See them in the app:\n\n")
	if link != "" {
		b.WriteString(link + "\n\n")
	}
	b.WriteString("You receive this because you turned on activity emails. Change or turn them off on the Activity page, under Settings.\n")
	subject = fmt.Sprintf("%d new activities in your %s drive", n, brand)
	if n == 1 {
		subject = fmt.Sprintf("New activity in your %s drive", brand)
	}
	return subject, b.String()
}

// activityPhrase says what an entry did, for reader, without the item's
// name: "uploaded a file" in English, "برفع ملف" (to follow "قام X") in
// Arabic.
func activityPhrase(lang string, r *activityRow, reader string) string {
	if lang != langArabic {
		return activitySentence(r, reader)
	}
	targetIsReader := r.Target != "" && r.Target == reader
	item := "ملف"
	if r.LinkType == linkFolder {
		item = "مجلد"
	}
	switch r.Act {
	case actFolderCreate:
		return "بإنشاء مجلد"
	case actFileUpload:
		return "برفع " + item
	case actFileEdit:
		return "بتعديل " + item
	case actRevisionRestore:
		return "باستعادة نسخة سابقة من " + item
	case actRename:
		return "بإعادة تسمية " + item
	case actMove:
		return "بنقل " + item
	case actCopy:
		return "بنسخ " + item
	case actTrash:
		return "بنقل " + item + " إلى سلة المهملات"
	case actRestore:
		return "باستعادة " + item + " من سلة المهملات"
	case actDelete:
		return "بحذف " + item + " نهائيًا"
	case actShareInvite:
		if targetIsReader {
			return "بمشاركة " + item + " معك"
		}
		return "بمشاركة " + item + " مع " + r.Detail
	case actShareJoin:
		return "بالانضمام إلى " + item + " تمت مشاركته معه"
	case actShareRemove:
		if targetIsReader {
			return "بإزالتك من " + item
		}
		return "بإزالة " + r.Detail + " من " + item
	case actShareStop:
		return "بإيقاف مشاركة " + item
	case actPublicLink:
		return "بإنشاء رابط عام إلى " + item
	case actPublicLinkStop:
		return "بحذف الرابط العام إلى " + item
	}
	return "بتعديل " + item
}
