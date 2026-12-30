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

بعد ذلك، يطلب منك التطبيق إعداد مؤسستك: اضغط «إعداد المؤسسة»، فيُنشئ ذلك مفتاح التشفير الخاص بمؤسستك في متصفحك، وبعدها يمكنك إضافة المستخدمين.

إذا كانت مؤسستك تسجّل الدخول عبر نظام الدخول الموحد الخاص بها، فاستخدمه من الآن فصاعدًا. تبقى كلمة المرور التي تختارها هنا كلمة مرور احتياطية تفتح مفاتيحك في متصفح جديد.

إذا لم تكن تتوقع هذا، فيمكنك تجاهل هذه الرسالة.
`, o, brand, link, email)
	}
	return fmt.Sprintf("Set up %s on %s", o, brand), fmt.Sprintf(
		`An organization, %s, was created for you on %s, and you are its administrator.

Choose your password here to activate your account:

%s

The link works for 7 days. Your account is %s, and you sign in with this email address.

After that, the app asks you to set up your organization: choose "Set up the organization". It makes your organization's encryption key in your browser. Then you can add your users.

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

ملفاتك تُشفَّر على أجهزتك قبل أن تصل إلى الخادم. إذا نسيت كلمة المرور ولم تكن لديك عبارة استعادة أو ملف استعادة، فقد تفقدها نهائيًا، ما لم تكن مؤسستك تدير مفاتيحك.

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

Your files are encrypted on your own devices before they reach the server. If you forget your password and have no recovery phrase or recovery file, they may be lost for good, unless your organization manages your keys.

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

// shareInviteMail tells someone with an account that an item was shared with
// them (notify.go). item is the name the client sent for the email, "" for
// none; message is the sharer's own note.
func shareInviteMail(lang, brand, inviter, item, message, invitee, link string) (subject, body string) {
	if lang == langArabic {
		return fmt.Sprintf("شارك %s %s معك", inviter, itemPhraseAr(item)), fmt.Sprintf(
			`شارك %[1]s %[2]s معك على %[3]s.
%[4]s
افتحه من هنا بعد تسجيل الدخول باسم %[5]s:

%[6]s

وصلتك هذه الرسالة لأن أحدهم شارك عنصرًا مع حسابك على %[3]s.
`, inviter, itemPhraseAr(item), brand, quoteMessageAr(message), invitee, link)
	}
	return fmt.Sprintf("%s shared %s with you", inviter, itemPhrase(item)), fmt.Sprintf(
		`%s shared %s with you on %s.
%s
Open it here, signed in as %s:

%s

You received this because someone shared an item with your %s account.
`, inviter, itemPhrase(item), brand, quoteMessage(message), invitee, link, brand)
}

// externalInviteMail asks someone without an account to create one to open
// a shared item (notify.go).
func externalInviteMail(lang, brand, inviter, item, message, invitee, link string) (subject, body string) {
	if lang == langArabic {
		return fmt.Sprintf("يريد %s مشاركة %s معك", inviter, itemPhraseAr(item)), fmt.Sprintf(
			`يريد %[1]s مشاركة %[2]s معك على %[3]s، وهو مساحة تخزين مشفرة تشفيرًا تامًا بين الطرفين.
%[4]s
لفتحه، أنشئ حسابًا بعنوان البريد الإلكتروني هذا (%[5]s):

%[6]s

بعد إنشاء حسابك، يمنحك تطبيق %[1]s الوصول في المرة التالية التي يُفتح فيها.

إذا لم تكن تتوقع هذا، فيمكنك تجاهل هذه الرسالة.
`, inviter, itemPhraseAr(item), brand, quoteMessageAr(message), invitee, link)
	}
	return fmt.Sprintf("%s wants to share %s with you", inviter, itemPhrase(item)), fmt.Sprintf(
		`%s wants to share %s with you on %s, an end-to-end encrypted drive.
%s
To open it, create an account with this email address (%s):

%s

Once you have an account, %s's app gives you access the next time it is open.

If you did not expect this, you can ignore this email.
`, inviter, itemPhrase(item), brand, quoteMessage(message), invitee, link, inviter)
}

// itemPhraseAr is itemPhrase in Arabic: «name», or "عنصرًا" for none.
func itemPhraseAr(name string) string {
	name = strings.TrimSpace(strings.NewReplacer("\r", " ", "\n", " ").Replace(name))
	if name == "" {
		return "عنصرًا"
	}
	return "«" + name + "»"
}

// quoteMessageAr is quoteMessage in Arabic.
func quoteMessageAr(msg string) string {
	msg = strings.TrimSpace(msg)
	if msg == "" {
		return ""
	}
	return "\nرسالة المرسل:\n\n> " + strings.ReplaceAll(msg, "\n", "\n> ") + "\n"
}

// calendarShareMail tells someone that a calendar was shared with them
// (calendar_sharing.go).
func calendarShareMail(lang, brand, inviter, calendar, invitee, link string, expires time.Time) (subject, body string) {
	if lang == langArabic {
		name := itemPhraseAr(calendar)
		return fmt.Sprintf("شارك %s التقويم %s معك", inviter, name), fmt.Sprintf(
			`شارك %[1]s التقويم %[2]s معك على %[3]s.

افتحه من هنا لقبول الدعوة أو رفضها، بعد تسجيل الدخول باسم %[4]s:

%[5]s

تنتهي صلاحية الدعوة في %[6]s.

وصلتك هذه الرسالة لأن أحدهم شارك تقويمًا مع حسابك على %[3]s.
`, inviter, name, brand, invitee, link, mailDate(lang, expires))
	}
	name := itemPhrase(calendar)
	return fmt.Sprintf("%s shared the calendar %s with you", inviter, name), fmt.Sprintf(
		`%s shared the calendar %s with you on %s.

Open it here to accept or decline, signed in as %s:

%s

The invitation expires on %s.

You received this because someone shared a calendar with your %s account.
`, inviter, name, brand, invitee, link, mailDate(lang, expires), brand)
}

// Subjects of code emails end with ": " and the code, which the operator
// panel hides (redactSubject).

// signupCodeMail is the code that proves an address at sign-up
// (email_verify.go).
func signupCodeMail(lang, brand, code string) (subject, body string) {
	if lang == langArabic {
		return fmt.Sprintf("رمز التحقق الخاص بك من %s: %s", brand, code), fmt.Sprintf(
			"رمز التحقق الخاص بك هو:\n\n    %s\n\nأدخله لإكمال إنشاء حسابك على %s. تنتهي صلاحيته خلال 10 دقائق.\n\nإذا لم تطلب هذا، فتجاهل هذه الرسالة.\n",
			code, brand)
	}
	return fmt.Sprintf("Your %s verification code: %s", brand, code), fmt.Sprintf(
		"Your verification code is:\n\n    %s\n\nEnter it to finish creating your %s account. It expires in 10 minutes.\n\nIf you did not ask for this, ignore this email.\n",
		code, brand)
}

// linkCodeMail is the code that opens a public link restricted to the
// recipient's address (public_email.go).
func linkCodeMail(lang, brand, code string) (subject, body string) {
	if lang == langArabic {
		return fmt.Sprintf("رمزك من %s لفتح رابط تمت مشاركته: %s", brand, code), fmt.Sprintf(
			"شارك أحدهم معك رابطًا على %s يقتصر الوصول إليه على عنوان بريدك الإلكتروني.\n\nرمزك هو:\n\n    %s\n\n"+
				"أدخله في صفحة الرابط لفتحه. تنتهي صلاحيته خلال 10 دقائق.\n\nإذا لم تطلب هذا، فتجاهل هذه الرسالة.\n",
			brand, code)
	}
	return fmt.Sprintf("Your %s code to open a shared link: %s", brand, code), fmt.Sprintf(
		"Someone shared a link with you on %s that is restricted to your email address.\n\nYour code is:\n\n    %s\n\n"+
			"Enter it on the link's page to open it. It expires in 10 minutes.\n\nIf you did not ask for this, ignore this email.\n",
		brand, code)
}

// linkCodeLockedMail tells a link's owner that its email codes were guessed
// at too often today (public_email.go). It names no link and no address:
// the owner finds them in the audit log or the sharing dialog.
func linkCodeLockedMail(lang, brand string, fails int) (subject, body string) {
	if lang == langArabic {
		return fmt.Sprintf("أُوقف أحد روابطك المقيّدة على %s بعد رموز خاطئة كثيرة", brand), fmt.Sprintf(
			"أُدخل %d رمزًا خاطئًا اليوم على رابط عام لك يقتصر على عناوين بريد محددة، فلم يعد الرابط يقبل رموزًا حتى انقضاء 24 ساعة.\n\n"+
				"قد يعني هذا أن أحدًا لديه الرابط يحاول تخمين رمز. ومن تريد مشاركتهم لا يستطيعون فتحه الآن.\n\n"+
				"لإعادة فتحه، احفظ قائمة العناوين من جديد في نافذة المشاركة. وإن لم تتوقع هذا، فاحذف الرابط وشارك رابطًا جديدًا.\n",
			fails)
	}
	return fmt.Sprintf("One of your restricted links on %s was locked after too many wrong codes", brand), fmt.Sprintf(
		"%d wrong codes were typed today on one of your public links that is restricted to certain email addresses, so the link takes no more codes for 24 hours.\n\n"+
			"Someone who has the link may be trying to guess a code. The people you shared it with cannot open it meanwhile.\n\n"+
			"To open it again, save its list of addresses again in the sharing dialog. If you did not expect this, delete the link and share a new one.\n",
		fails)
}

// recoveryEmailMail asks the owner of a new recovery address to confirm it
// (account_recovery_email_verify.go).
func recoveryEmailMail(lang, brand, link string) (subject, body string) {
	if lang == langArabic {
		return fmt.Sprintf("أكّد عنوان بريد الاستعادة لحسابك على %s", brand), fmt.Sprintf(
			"أُضيف هذا العنوان بريدًا إلكترونيًا للاستعادة لحساب على %s.\n\n"+
				"لتأكيد أنه عنوانك، افتح هذا الرابط خلال 24 ساعة:\n\n%s\n\n"+
				"إذا لم تُضفه أنت، فيمكنك تجاهل هذه الرسالة ويبقى العنوان غير مؤكد.\n",
			brand, link)
	}
	return fmt.Sprintf("Verify your %s recovery email address", brand), fmt.Sprintf(
		"This address was added as the recovery email of a %s account.\n\n"+
			"To confirm it is yours, open this link within 24 hours:\n\n%s\n\n"+
			"If you did not add it, you can ignore this email and the address stays unverified.\n",
		brand, link)
}

// forgotUsernameMail lists the usernames that use an address
// (account_forgot_username.go). list is one indented name per line.
func forgotUsernameMail(lang, brand string, names int, list, link string) (subject, body string) {
	if lang == langArabic {
		subject = fmt.Sprintf("اسم المستخدم الخاص بك على %s", brand)
		intro := "اسم المستخدم لحسابك على " + brand + " هو:"
		if names > 1 {
			subject = fmt.Sprintf("أسماء المستخدم الخاصة بك على %s", brand)
			intro = "تستخدم حسابات " + brand + " التالية عنوان البريد الإلكتروني هذا:"
		}
		return subject, fmt.Sprintf(
			"طلب أحدهم اسم المستخدم المرتبط بعنوان البريد الإلكتروني هذا على %s.\n\n%s\n\n%s\n"+
				"سجّل الدخول به من:\n\n%s\n\nإذا لم تطلب هذا، فيمكنك تجاهل هذه الرسالة.\n",
			brand, intro, list, link)
	}
	subject = fmt.Sprintf("Your %s username", brand)
	intro := "The username of your " + brand + " account is:"
	if names > 1 {
		subject = fmt.Sprintf("Your %s usernames", brand)
		intro = "These " + brand + " accounts use this email address:"
	}
	return subject, fmt.Sprintf(
		"Someone asked for the username that goes with this email address on %s.\n\n%s\n\n%s\n"+
			"Sign in with it at %s.\n\nIf you did not ask for this, you can ignore this email.\n",
		brand, intro, list, link)
}

// calendarHeldInviteMail tells an attendee who has not set up Calendar yet
// that an event invitation waits for them there. The event's details are
// end-to-end encrypted, so it names only the organizer.
func calendarHeldInviteMail(lang, brand, organizer, invitee, link string) (subject, body string) {
	if lang == langArabic {
		return fmt.Sprintf("دعاك %s إلى حدث", organizer), fmt.Sprintf(
			`دعاك %[1]s إلى حدث على %[2]s.

افتح التقويم بعد تسجيل الدخول باسم %[3]s لترى الدعوة وترد عليها:

%[4]s

وصلتك هذه الرسالة لأن أحدهم دعا حسابك على %[2]s إلى حدث، ولم تفتح التقويم بعد.
`, organizer, brand, invitee, link)
	}
	return fmt.Sprintf("%s invited you to an event", organizer), fmt.Sprintf(
		`%s invited you to an event on %s.

Open Calendar, signed in as %s, to see the invitation and answer it:

%s

You received this because someone invited your %s account to an event and you have not opened Calendar yet.
`, organizer, brand, invitee, link, brand)
}

// twoFactorResetMail tells someone that another person removed their
// second factors (twofactor_reset.go). org is the name of the organization
// whose administrator did it, "" when the server's operator did.
func twoFactorResetMail(lang, brand, org string, at time.Time, link string) (subject, body string) {
	day := mailDateTime(lang, at)
	if lang == langArabic {
		who := "مشغّل الخادم"
		if org != "" {
			who = "أحد مسؤولي " + quoteName(lang, org)
		}
		return fmt.Sprintf("أُزيلت المصادقة الثنائية من حسابك على %s", brand), fmt.Sprintf(
			`أزال %[1]s في %[2]s تطبيق المصادقة ومفاتيح الأمان من حسابك على %[3]s، وسُجّل خروجك من كل أجهزتك.

إذا كنت طلبت ذلك لأنك فقدت هاتفك أو مفتاحك، فسجّل الدخول وأعدّ تطبيق مصادقة أو مفتاح أمان جديدًا في الحال:

%[4]s

إذا لم تطلبه، فتواصل مع مسؤولك فورًا، وغيّر كلمة المرور: قد يحاول شخص آخر الدخول إلى حسابك.
`, who, day, brand, link)
	}
	who := "The server's operator"
	if org != "" {
		who = "An administrator of " + quoteName(lang, org)
	}
	return fmt.Sprintf("Two-factor sign-in was removed from your %s account", brand), fmt.Sprintf(
		`%[1]s removed the authenticator app and security keys from your %[3]s account on %[2]s, and signed you out on every device.

If you asked for this because you lost your phone or key, sign in and set up a new authenticator app or security key straight away:

%[4]s

If you did not ask for it, contact your administrator at once and change your password: someone else may be trying to get into your account.
`, who, day, brand, link)
}

// orgNetworksOffMail tells an organization's administrators that the
// server's operator turned off its allowed networks (org_networks.go).
func orgNetworksOffMail(lang, brand, org string, at time.Time, link string) (subject, body string) {
	o := quoteName(lang, org)
	day := mailDateTime(lang, at)
	if lang == langArabic {
		return fmt.Sprintf("أُوقفت قائمة الشبكات المسموح بها لـ%s", o), fmt.Sprintf(
			`أوقف مشغّل %[2]s في %[3]s قائمة الشبكات المسموح بها للمؤسسة %[1]s. يستطيع أفرادها الآن الدخول من أي شبكة.

بقيت القائمة محفوظة. راجعها وأعد تشغيلها من صفحة الأمان في إعدادات المؤسسة:

%[4]s

إذا لم يطلب أحد في مؤسستك ذلك، فتواصل مع الجهة التي تدير %[2]s.
`, o, brand, day, link)
	}
	return fmt.Sprintf("Allowed networks were turned off for %s", o), fmt.Sprintf(
		`The operator of %[2]s turned off the allowed networks of the organization %[1]s on %[3]s. Its people can now sign in from any network.

The list is kept. Check it and turn it back on from the organization's security settings:

%[4]s

If nobody in your organization asked for this, contact whoever runs %[2]s.
`, o, brand, day, link)
}
