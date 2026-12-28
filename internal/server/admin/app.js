"use strict";
// The operator console. Plain DOM, no dependencies; every text from the
// server is inserted with textContent, never as HTML. Pages are routed by
// the location hash: #/overview, #/orgs, #/orgs/<id>, #/users, #/audit,
// #/signup. Texts go through t(), in English or Arabic.

const $ = (id) => document.getElementById(id);
const publicPaths = ["api/login", "api/enroll", "api/enroll/confirm", "api/state"];
const state = { oplog: { offset: 0, q: "" }, setupCode: "", users: { offset: 0, q: "" }, orgs: { offset: 0, q: "" }, audit: { offset: 0, q: "" }, openUser: null, overview: null, mail: { offset: 0, q: "", state: "" } };

// ---- Language and theme ----------------------------------------------------

const AR = {
  "Give {email} ...": "امنح {email} ...",
  "The two passwords are not the same": "كلمتا المرور غير متطابقتين",
  "Your account is ready. Sign in with it now.": "حسابك جاهز. سجّل الدخول به الآن.",
  "Signed in as {name}": "مسجّل الدخول باسم {name}",
  "Operators": "المشغّلون",
  "Waiting for setup until {when}": "بانتظار الإعداد حتى {when}",
  "Waiting for setup": "بانتظار الإعداد",
  "Disabled": "معطّل",
  "you": "أنت",
  "New setup code for {name}:": "رمز إعداد جديد لـ {name}:",
  "It works once, until {when}. Their old password, app, sessions and tokens no longer work.": "يعمل مرة واحدة حتى {when}. لم تعد كلمة المرور القديمة والتطبيق والجلسات والرموز تعمل.",
  "Enable": "تفعيل",
  "Disable": "تعطيل",
  "Disable {name}? They are signed out and their tokens stop working.": "تعطيل {name}؟ سيُسجَّل خروجه وتتوقف رموزه عن العمل.",
  "Reset password and app": "إعادة تعيين كلمة المرور والتطبيق",
  "Reset {name}? Their password and authenticator app stop working, and they get a new setup code.": "إعادة تعيين {name}؟ تتوقف كلمة المرور وتطبيق المصادقة عن العمل، ويحصل على رمز إعداد جديد.",
  "added by {name}": "أضافه {name}",
  "name, such as alice": "الاسم، مثل alice",
  "Operator name": "اسم المشغّل",
  "Setup code for {name}:": "رمز الإعداد لـ {name}:",
  "Give it to them. It works once, until {when}: they open this panel, choose Set up an account, and add an authenticator app.": "سلّمه له. يعمل مرة واحدة حتى {when}: يفتح هذه اللوحة، ويختار إعداد حساب، ثم يضيف تطبيق مصادقة.",
  "Add operator": "إضافة مشغّل",
  "(no label)": "(بلا وصف)",
  "Revoke": "إلغاء",
  "label, such as backup script": "وصف، مثل نص النسخ الاحتياطي",
  "Label": "الوصف",
  "Days": "الأيام",
  "Your new API token:": "رمز الواجهة البرمجية الجديد:",
  "It is shown once. It works until {date}.": "يظهر مرة واحدة فقط. يعمل حتى {date}.",
  "Make token": "إنشاء رمز",
  "Everyone who runs this server has their own account, with a password and an authenticator app. What each of them does is in the operator log.": "لكل من يشغّل هذا الخادم حسابه الخاص بكلمة مرور وتطبيق مصادقة. ما يفعله كل منهم مسجّل في سجل المشغّلين.",
  "No operators": "لا يوجد مشغّلون",
  "Your API tokens": "رموز الواجهة البرمجية الخاصة بك",
  "Scripts send a token as Authorization: Bearer … and act as you. A token can use the API, but cannot add operators or make tokens.": "ترسل النصوص البرمجية الرمز في ترويسة Authorization: Bearer … وتعمل باسمك. يستطيع الرمز استخدام الواجهة البرمجية، لكنه لا يستطيع إضافة مشغّلين أو إنشاء رموز.",
  "Token": "الرمز",
  "Expires": "ينتهي",
  "Last used": "آخر استخدام",
  "No tokens": "لا توجد رموز",
  "Operator log": "سجل المشغّلين",
  "Search by operator, action or ID": "ابحث بالمشغّل أو الإجراء أو المعرّف",
  "Chain intact: {n} entries. Latest hash {hash}… (keep it elsewhere now and then to check later).": "السلسلة سليمة: {n} إدخال. آخر بصمة {hash}… (احفظها في مكان آخر من حين لآخر للتحقق لاحقًا).",
  "The operator log does not check out: {problem}.": "سجل المشغّلين لا يجتاز التحقق: {problem}.",
  "No entries": "لا توجد إدخالات",
  "Sign in with your operator account.": "سجّل الدخول بحساب المشغّل الخاص بك.",
  "Password": "كلمة المرور",
  "Code from your authenticator app": "الرمز من تطبيق المصادقة",
  "Two-factor sign-in is off on this server (a development setting). The code may be left empty.": "التحقق بخطوتين معطّل على هذا الخادم (إعداد للتطوير). يمكن ترك الرمز فارغًا.",
  "Continue without an authenticator app (development server)": "المتابعة دون تطبيق مصادقة (خادم تطوير)",
  "Two-factor sign-in is off": "التحقق بخطوتين معطّل",
  "No operator account exists yet. On the server, run": "لا يوجد حساب مشغّل بعد. شغّل على الخادم",
  "and use the setup code it prints.": "واستخدم رمز الإعداد الذي يطبعه.",
  "Set up an account with a setup code": "إعداد حساب برمز إعداد",
  "Your operator name": "اسم المشغّل الخاص بك",
  "Continue": "متابعة",
  "Back to sign-in": "العودة إلى تسجيل الدخول",
  "Set up your account": "إعداد حسابك",
  "Setup code": "رمز الإعداد",
  "Choose a password (at least 12 characters)": "اختر كلمة مرور (12 حرفًا على الأقل)",
  "The password again": "كلمة المرور مرة أخرى",
  "Add an authenticator app": "إضافة تطبيق مصادقة",
  "In your authenticator app (such as 1Password, Google Authenticator or Microsoft Authenticator), add an account by entering this key by hand. The account is": "في تطبيق المصادقة (مثل 1Password أو Google Authenticator أو Microsoft Authenticator)، أضف حسابًا بإدخال هذا المفتاح يدويًا. اسم الحساب",
  "Setup address, for apps that take one": "عنوان الإعداد، للتطبيقات التي تقبله",
  "Then enter the code the app shows": "ثم أدخل الرمز الذي يعرضه التطبيق",
  "Finish": "إنهاء",
  "Server operator": "مشغّل الخادم",
  "You run this server for every organization. Their files stay end-to-end encrypted: this console holds no key that opens them. What you do here is kept in the operator log.": "تشغّل هذا الخادم لكل المنظمات. تبقى ملفاتها مشفّرة من طرف إلى طرف: لا تملك هذه اللوحة أي مفتاح يفتحها. ما تفعله هنا يُحفظ في سجل المشغّلين.",
  "Server": "الخادم",
  "Operations": "التشغيل",
  "Operator access": "وصول المشغّلين",
  "High contrast": "تباين عالٍ",
  "High contrast dark": "تباين عالٍ داكن",
  "Customer's realm {name}": "نطاق العميل {name}",
  "Admin group": "مجموعة المشرفين",
  "administrators: {n}": "المشرفون: {n}",
  "Synced: {d} deactivated, {r} reactivated, {p} made administrators, {m} no longer administrators.": "تمت المزامنة: {d} أوقف، {r} أعيد تفعيله، {p} أصبحوا مشرفين، {m} لم يعودوا مشرفين.",
  "Set the admin group": "تعيين مجموعة المشرفين",
  "User Admin group": "مجموعة مشرفي المستخدمين",
  "Security Admin group": "مجموعة مشرفي الأمان",
  "Team group": "مجموعة الفرق",
  "Storage group": "مجموعة مساحة التخزين",
  "teams: {n}": "الفرق: {n}",
  "Set the realm groups": "تعيين مجموعات النطاق",
  "Roles changed: {c}. Teams changed: {k}.": "أدوار تغيّرت: {c}. فرق تغيّرت: {k}.",
  "Top-level groups of the realm. Members of a role group get that role within a minute (the admin group: Owner), and leaving it removes it. Each subgroup of the team group is a read-only team. Each subgroup of the storage group named after a storage tier puts its members on that tier. Empty: chosen in the web app.": "مجموعات المستوى الأعلى في النطاق. يحصل أعضاء مجموعة الدور على ذلك الدور خلال دقيقة (مجموعة المشرفين: المالك)، ومن يغادرها يفقده. كل مجموعة فرعية من مجموعة الفرق فريقٌ للقراءة فقط. كل مجموعة فرعية من مجموعة التخزين تحمل اسم فئة تخزين تضع أعضاءها في تلك الفئة. فارغ: يُختار من تطبيق الويب.",
  "Members of this realm group become the organization's administrators within a minute; leaving it demotes them. Empty: administrators are chosen in the web app.": "يصبح أعضاء هذه المجموعة في النطاق مشرفين على المؤسسة خلال دقيقة، ومن يغادرها يفقد ذلك. فارغ: يُختار المشرفون من تطبيق الويب.",
  "This realm is the customer's own: its users, passwords and two-factor are managed where the realm is run, not from here.": "هذا النطاق خاص بالعميل: مستخدموه وكلمات مرورهم والتحقق بخطوتين تُدار حيث يُشغَّل النطاق، لا من هنا.",
  "Detach the realm": "فصل النطاق",
  "The realm and its users stay; only Drive's client is removed from it. Its people can no longer sign in to Drive until it is attached again.": "يبقى النطاق ومستخدموه؛ يُزال منه عميل Drive فقط. لن يتمكن أفراده من الدخول إلى Drive حتى يُربط من جديد.",
  "Attach a realm that already exists": "ربط نطاق موجود",
  "For a customer whose realm we already run for their other apps. Only Drive's client is added to it; its users and settings are never changed.": "لعميل نشغّل نطاقه بالفعل لتطبيقاته الأخرى. يُضاف إليه عميل Drive فقط؛ لا يتغير مستخدموه ولا إعداداته أبداً.",
  "Realm": "النطاق",
  "Email domains it signs in": "نطاقات البريد التي يُدخلها",
  "Or one email domain they own": "أو نطاق بريد واحد يملكونه",
  "Admin group (optional)": "مجموعة المشرفين (اختياري)",
  "With shared domains such as gmail.com, people sign in at the organization's own web address only. With one domain they own, they can sign in anywhere.": "مع النطاقات المشتركة مثل gmail.com يدخل الأفراد من عنوان المؤسسة الخاص فقط. ومع نطاق واحد يملكونه يمكنهم الدخول من أي مكان.",
  "Attach realm": "ربط النطاق",
  "Match people": "مطابقة الأفراد",
  "by email domain, anywhere": "حسب نطاق البريد، من أي مكان",
  "on its own web address only": "من عنوانها الخاص فقط",
  "{state} for addresses on {domains}, on the organization's own web address · {n} people sign in this way.": "{state} للعناوين على {domains}، من عنوان المؤسسة الخاص · {n} يدخلون بهذه الطريقة.",
  "vaultdrive": "vaultdrive",
  "Operator": "المشغّل",
  "Operator console": "لوحة المشغّل",
  "Sign in with the server's operator token.": "سجّل الدخول برمز المشغّل الخاص بالخادم.",
  "Operator token": "رمز المشغّل",
  "Sign in": "تسجيل الدخول",
  "Sign out": "تسجيل الخروج",
  "Overview": "نظرة عامة",
  "Organizations": "المؤسسات",
  "Users": "المستخدمون",
  "Audit log": "سجل التدقيق",
  "Sign-up": "التسجيل",
  "Theme": "المظهر",
  "Automatic": "تلقائي",
  "Light": "فاتح",
  "Dark": "داكن",
  "Language": "اللغة",
  "Create organization": "إنشاء مؤسسة",
  "Organization": "المؤسسة",
  "Storage": "التخزين",
  "Owner": "المالك",
  "Created": "تاريخ الإنشاء",
  "Status": "الحالة",
  "User": "المستخدم",
  "Search by name or email": "ابحث بالاسم أو البريد",
  "Search by name or ID": "ابحث بالاسم أو المعرّف",
  "Search by user, organization ID or action": "ابحث بالمستخدم أو معرّف المؤسسة أو الإجراء",
  "No users": "لا يوجد مستخدمون",
  "No organizations yet": "لا توجد مؤسسات بعد",
  "No events": "لا توجد أحداث",
  "Previous": "السابق",
  "Next": "التالي",
  "{from}–{to} of {total}": "{from}–{to} من {total}",
  "Suspended": "موقوف",
  "Active": "نشط",
  "Signed in": "متصل",
  "admin": "مسؤول",
  "never": "أبدًا",
  "Organizations served": "المؤسسات المخدومة",
  "Users in total": "إجمالي المستخدمين",
  "{n} suspended": "{n} موقوف",
  "Stored": "المخزّن",
  "{size} allotted": "{size} مخصّص",
  "Sign-in sessions": "جلسات الدخول",
  "Sign-up is {mode}": "التسجيل {mode}",
  "open": "مفتوح",
  "invite only": "بالدعوة فقط",
  "closed": "مغلق",
  "Our sign-in": "تسجيل الدخول لدينا",
  "On": "مفعّل",
  "Off": "متوقف",
  "Customer web addresses": "عناوين العملاء",
  "Key transparency": "شفافية المفاتيح",
  "No CT log list": "لا توجد قائمة سجلات CT",
  "The web apps stop checking keys 70 days after their build. See docs/key-transparency.md.": "تتوقف تطبيقات الويب عن التحقق من المفاتيح بعد 70 يومًا من بنائها. راجع docs/key-transparency.md.",
  "CT log list of {date}": "قائمة سجلات CT بتاريخ {date}",
  "Last fetch failed": "فشل آخر جلب",
  "Stops on {date}": "يتوقف في {date}",
  "under {domain}": "تحت {domain}",
  "not set up": "غير مُعدّ",
  "Recent activity": "آخر النشاطات",
  "See all": "عرض الكل",
  "When": "الوقت",
  "Who": "من",
  "Action": "الإجراء",
  "Details": "التفاصيل",
  "Address": "العنوان",
  "Operator": "المشغّل",
  "server": "الخادم",
  "{used} of {max}": "{used} من {max}",
  "{n} invited": "{n} مدعو",
  "{size} given to users": "{size} موزّع على المستخدمين",
  "(unnamed)": "(بدون اسم)",
  "Set quota": "تعيين الحصة",
  "Quota in GB": "الحصة بالجيجابايت",
  "Suspend": "إيقاف",
  "Unsuspend": "إلغاء الإيقاف",
  "Delete…": "حذف…",
  "Delete forever": "حذف نهائي",
  "Type {name} to confirm": "اكتب {name} للتأكيد",
  "ID": "المعرّف",
  "Last sign-in": "آخر دخول",
  "Sessions": "الجلسات",
  "Copy": "نسخ",
  "Copied": "تم النسخ",
  "Organization not found.": "لم يتم العثور على المؤسسة.",
  "Back to organizations": "العودة إلى المؤسسات",
  "Members": "الأعضاء",
  "Web address": "عنوان الويب",
  "Not set up": "غير مُعدّ",
  "Working": "يعمل",
  "Waiting": "بانتظار",
  "Needs attention": "يحتاج إلى متابعة",
  "Name": "الاسم",
  "Save": "حفظ",
  "Check now": "تحقق الآن",
  "Where its people sign in": "أين يسجّل موظفوها الدخول",
  "Until someone in the organization uses this address, its people can also sign in at the main address. After that they sign in here only, and the main address treats their accounts as unknown.": "إلى أن يستخدم أحد في المؤسسة هذا العنوان، يستطيع موظفوها أيضًا تسجيل الدخول من العنوان الرئيسي. بعد ذلك يسجّلون الدخول من هنا فقط، ويعامل العنوان الرئيسي حساباتهم كأنها غير موجودة.",
  "Its people sign in at this address only. The main address treats their accounts as unknown.": "يسجّل موظفوها الدخول من هذا العنوان فقط. ويعامل العنوان الرئيسي حساباتهم كأنها غير موجودة.",
  "If this address stops working, let them use the main address for a while. It is recorded in the audit log.": "إذا توقف هذا العنوان عن العمل، اسمح لهم باستخدام العنوان الرئيسي لفترة. ويُسجَّل ذلك في سجل التدقيق.",
  "Allow the main address": "السماح بالعنوان الرئيسي",
  "for {n} hours": "لمدة {n} ساعة",
  "Its people can also sign in at the main address until {when}.": "يستطيع موظفوها أيضًا تسجيل الدخول من العنوان الرئيسي حتى {when}.",
  "Close the main address now": "إغلاق العنوان الرئيسي الآن",
  "Main address allowed": "العنوان الرئيسي مسموح",
  "This address only": "هذا العنوان فقط",
  "Not used yet": "لم يُستخدم بعد",
  "Mark as not used yet": "اعتباره غير مستخدم بعد",
  "Remove": "إزالة",
  "People use {drive} and sign in at {account}.": "يستخدم الأشخاص {drive} ويسجّلون الدخول عبر {account}.",
  "Give the organization its own address under {domain}. Its people then use drive.<name>.{domain} and see only their company's sign-in.": "امنح المؤسسة عنوانًا خاصًا تحت {domain}. يستخدم موظفوها عندها drive.<name>.{domain} ولا يرون إلا صفحة دخول شركتهم.",
  "This server has no domain for customer addresses (set VAULTDRIVE_PUBLIC_URL, or VAULTDRIVE_CUSTOMER_DOMAIN).": "لا يملك هذا الخادم نطاقًا لعناوين العملاء (اضبط VAULTDRIVE_PUBLIC_URL أو VAULTDRIVE_CUSTOMER_DOMAIN).",
  "Address points here": "العنوان يشير إلى هذا الخادم",
  "Checked {when}.": "آخر فحص {when}.",
  "Not checked yet.": "لم يُفحص بعد.",
  "Checked again every few minutes for a week.": "يُعاد الفحص كل بضع دقائق لمدة أسبوع.",
  "Security certificate": "شهادة الأمان",
  "Valid for every host until {date}.": "صالحة لكل العناوين حتى {date}.",
  "Being issued. This usually takes a minute or two after the address points here.": "قيد الإصدار. يستغرق ذلك عادة دقيقة أو دقيقتين بعد أن يشير العنوان إلى الخادم.",
  "Missing for: {hosts}": "مفقودة لـ: {hosts}",
  "Comes after the address points here.": "تأتي بعد أن يشير العنوان إلى الخادم.",
  "Sign-in follows": "تسجيل الدخول يتبع العنوان",
  "Their sign-in realm sends people back to this address.": "يعيد نطاق تسجيل الدخول الأشخاص إلى هذا العنوان.",
  "Without our sign-in, people sign in with a password at this address.": "بدون تسجيل الدخول لدينا، يسجّل الأشخاص الدخول بكلمة مرور على هذا العنوان.",
  "This organization uses its own domain, {domain}. Customer domains are no longer offered: remove it and give it an address under {parent}.": "تستخدم هذه المؤسسة نطاقها الخاص {domain}. لم تعد نطاقات العملاء الخاصة متاحة: أزله وامنحها عنوانًا تحت {parent}.",
  "Letters, digits and hyphens.": "أحرف وأرقام وشرطات.",
  "Sign-in": "تسجيل الدخول",
  "Realm {name}": "النطاق {name}",
  "Open console": "فتح وحدة التحكم",
  "Sync now": "مزامنة الآن",
  "Two-factor required": "التحقق بخطوتين مطلوب",
  "Two-factor optional": "التحقق بخطوتين اختياري",
  "Require two-factor": "اشتراط التحقق بخطوتين",
  "Stop requiring two-factor": "إلغاء اشتراط التحقق بخطوتين",
  "People": "الأشخاص",
  "Deactivated": "معطّلون",
  "Last sync": "آخر مزامنة",
  "not yet": "ليس بعد",
  "Last sync failed: {err}": "فشلت آخر مزامنة: {err}",
  "Realm user": "مستخدم النطاق",
  "Reset password or add user": "إعادة تعيين كلمة المرور أو إضافة مستخدم",
  "New realm user {email}:": "مستخدم نطاق جديد {email}:",
  "New temporary password for {email}:": "كلمة مرور مؤقتة جديدة لـ {email}:",
  "Shown only now.": "تظهر الآن فقط.",
  "Synced: {d} deactivated, {r} reactivated.": "تمت المزامنة: {d} معطّل، {r} أعيد تفعيله.",
  "Give this organization its own realm in our single sign-on. Its people sign in there; you set the password rules and two-factor.": "امنح هذه المؤسسة نطاقًا خاصًا في نظام الدخول الموحّد لدينا. يسجّل موظفوها الدخول هناك، وأنت تحدد قواعد كلمات المرور والتحقق بخطوتين.",
  "Email domain": "نطاق البريد",
  "Realm name (optional)": "اسم النطاق (اختياري)",
  "Administrator (default: the owner)": "المسؤول (الافتراضي: المالك)",
  "Two-factor for everyone": "التحقق بخطوتين للجميع",
  "Create realm": "إنشاء النطاق",
  "Our single sign-on is not set up on this server (VAULTDRIVE_KEYCLOAK_URL).": "نظام الدخول الموحّد غير مُعدّ على هذا الخادم (VAULTDRIVE_KEYCLOAK_URL).",
  "Sign-in realm {realm} is ready.": "نطاق تسجيل الدخول {realm} جاهز.",
  "Give {email} this temporary password for the realm's console. It is shown only now:": "أعطِ {email} كلمة المرور المؤقتة هذه لوحدة تحكم النطاق. تظهر الآن فقط:",
  "They sign in at {url} and choose a new password.": "يسجّلون الدخول عبر {url} ويختارون كلمة مرور جديدة.",
  "They set up an authenticator app (two-factor is on).": "يُعدّون تطبيق مصادقة (التحقق بخطوتين مفعّل).",
  "They add their people in Drive's Users page, or in the realm's console, with addresses on {domain}.": "يضيفون موظفيهم من صفحة المستخدمين في Drive، أو من وحدة تحكم النطاق، بعناوين على {domain}.",
  "External identity provider": "مزوّد هوية خارجي",
  "Use the customer's own identity provider instead (advanced)": "استخدام مزوّد الهوية الخاص بالعميل بدلًا من ذلك (متقدم)",
  "Issuer URL": "عنوان المُصدِر",
  "Client ID": "معرّف العميل",
  "Client secret": "سر العميل",
  "unchanged": "دون تغيير",
  "Turn on": "تشغيل",
  "Turn off": "إيقاف",
  "Not set up.": "غير مُعدّ.",
  "{state} for addresses on {domain} · {n} people sign in this way.": "{state} للعناوين على {domain} · {n} أشخاص يسجّلون الدخول بهذه الطريقة.",
  "In the provider, register a confidential client with the redirect URI {uri}.": "في المزوّد، سجّل عميلًا سريًا بعنوان إعادة التوجيه {uri}.",
  "The organization's administrator still has to turn on multi-user support in the web app (Settings, Multi-user support) before new people can join.": "ما زال على مسؤول المؤسسة تفعيل دعم تعدد المستخدمين في تطبيق الويب (الإعدادات، دعم تعدد المستخدمين) قبل أن ينضم أشخاص جدد.",
  "Limits": "الحدود",
  "Storage, GB": "التخزين، جيجابايت",
  "Most users": "أقصى عدد للمستخدمين",
  "default": "افتراضي",
  "Leave a field empty to use the server's default. Storage is what the organization's admins share out among its users.": "اترك الحقل فارغًا لاستخدام القيمة الافتراضية للخادم. التخزين هو ما يوزّعه مسؤولو المؤسسة على مستخدميها.",
  "Show users": "عرض المستخدمين",
  "Watermark": "العلامة المائية",
  "Watermark on": "العلامة المائية مفعّلة",
  "Text": "النص",
  "Opacity %": "الشفافية %",
  "Preview": "المعاينة",
  "Download": "التنزيل",
  "Print": "الطباعة",
  "Also for the drive's owner": "أيضًا لمالك المساحة",
  "Locked (shares cannot turn it off)": "مقفلة (لا يمكن للمشاركات إيقافها)",
  "Applies to": "تُطبَّق على",
  "Placeholders: {email} {name} {date} {time} {ip} {file}. The viewer's apps draw it after decrypting; the server never sees the files.": "العناصر: {email} {name} {date} {time} {ip} {file}. ترسمها تطبيقات المشاهد بعد فك التشفير، ولا يرى الخادم الملفات أبدًا.",
  "{n} shares have their own setting": "{n} مشاركة لها إعدادها الخاص",
  "Locked": "مقفلة",
  "Suspend or delete": "الإيقاف أو الحذف",
  "Suspend the organization": "إيقاف المؤسسة",
  "Its people cannot sign in until you unsuspend it. Nothing is deleted.": "لا يستطيع موظفوها الدخول حتى تلغي الإيقاف. لا يُحذف شيء.",
  "Unsuspend all users": "إلغاء إيقاف جميع المستخدمين",
  "Delete the organization": "حذف المؤسسة",
  "Deletes it with all its users, files, sign-in realm and web address. This cannot be undone.": "يحذفها مع كل مستخدميها وملفاتها ونطاق الدخول وعنوان الويب. لا يمكن التراجع عن ذلك.",
  "Delete with all {n} users": "حذف مع كل المستخدمين ({n})",
  "Administrator's invitation": "دعوة المسؤول",
  "Not sent": "لم تُرسل",
  "Sent": "أُرسلت",
  "Nothing has been emailed to {email} yet. Check that the web address and sign-in are set up, then send the invitation. Its link works for 7 days from when it is sent.": "لم يُرسل شيء إلى {email} بعد. تحقق من إعداد عنوان الويب وتسجيل الدخول، ثم أرسل الدعوة. يعمل رابطها 7 أيام من وقت إرسالها.",
  "Sent to {email} on {when}. The link works until {date}.": "أُرسلت إلى {email} في {when}. يعمل الرابط حتى {date}.",
  "Sending again emails a new link; the one sent before stops working.": "الإرسال مرة أخرى يرسل رابطًا جديدًا، ويتوقف الرابط السابق عن العمل.",
  "Send invitation": "إرسال الدعوة",
  "Send anyway": "أرسل على أي حال",
  "Send again": "أرسل مرة أخرى",
  "{url} does not work yet: {why} The link in the email may not open until it does.": "{url} لا يعمل بعد: {why} قد لا يفتح الرابط في البريد حتى يعمل.",
  "the address does not point here.": "العنوان لا يشير إلى هذا الخادم.",
  "its security certificate is not issued yet.": "لم تُصدر شهادة الأمان بعد.",
  "Nothing is emailed yet. Once its web address and sign-in look right, send {email} the invitation from the organization's page.": "لم يُرسل شيء بعد. عندما يبدو عنوان الويب وتسجيل الدخول صحيحين، أرسل الدعوة إلى {email} من صفحة المؤسسة.",
  "Invite the administrator by email to choose their own password (you send it from the organization's page)": "ادعُ المسؤول بالبريد لاختيار كلمة مروره (ترسلها من صفحة المؤسسة)",
  "First user (default: the owner)": "المستخدم الأول (الافتراضي: المالك)",
  "The email domain is that of the company's staff, such as acme.com: everyone with an address on it signs in through this realm. The first user signs in to Drive; your team keeps running the realm.": "نطاق البريد هو نطاق بريد موظفي الشركة، مثل acme.com: كل من له عنوان عليه يسجّل الدخول عبر هذا النطاق. المستخدم الأول يسجّل الدخول إلى Drive، ويبقى فريقك من يدير النطاق.",
  "Give {email} this temporary password. It is shown only now:": "أعطِ {email} كلمة المرور المؤقتة هذه. تظهر الآن فقط:",
  "First they open the invitation email, choose their Drive password, and turn on Multi-user support in Settings. That makes the organization's encryption key in their browser.": "أولًا يفتحون رسالة الدعوة، ويختارون كلمة مرور Drive، ويفعّلون دعم المستخدمين المتعددين من الإعدادات. هذا ينشئ مفتاح التشفير الخاص بالمؤسسة في متصفحهم.",
  "From then on they sign in through the company sign-in with this password, and choose a new one. Their Drive password stays as the backup password that unlocks their keys on a new browser.": "بعد ذلك يسجّلون الدخول عبر تسجيل دخول الشركة بكلمة المرور هذه، ويختارون كلمة جديدة. تبقى كلمة مرور Drive كلمة احتياطية تفتح مفاتيحهم في متصفح جديد.",
  "They add their people in Drive's Users page, with addresses on {domain}.": "يضيفون موظفيهم من صفحة المستخدمين في Drive، بعناوين على {domain}.",
  "Delete the realm": "حذف النطاق",
  "Its people can no longer sign in until it is made again. Their files stay.": "لن يتمكن موظفوها من تسجيل الدخول حتى يُنشأ النطاق من جديد. تبقى ملفاتهم.",
  "Deletes the realm and everyone in it. People of this organization then sign in with a password.": "يحذف النطاق وكل من فيه. يسجّل موظفو المؤسسة بعدها الدخول بكلمة مرور.",
  "Organization name": "اسم المؤسسة",
  "First administrator's email": "بريد المسؤول الأول",
  "Administrator's name (optional)": "اسم المسؤول (اختياري)",
  "Users (seats)": "المستخدمون (المقاعد)",
  "Storage for the organization, GB": "تخزين المؤسسة، جيجابايت",
  "Email domain for our sign-in": "نطاق البريد لتسجيل الدخول لدينا",
  "Optional. People with addresses on it sign in through the organization's own realm.": "اختياري. يسجّل الأشخاص ذوو العناوين على هذا النطاق الدخول عبر نطاق المؤسسة الخاص.",
  "Leave users or storage empty to use the server's default.": "اترك المستخدمين أو التخزين فارغًا لاستخدام القيمة الافتراضية.",
  "Create": "إنشاء",
  "Cancel": "إلغاء",
  "Close": "إغلاق",
  "Done": "تم",
  "Creating…": "جارٍ الإنشاء…",
  "The organization": "المؤسسة",
  "Its web address": "عنوان الويب",
  "Its sign-in realm": "نطاق تسجيل الدخول",
  "{name} is created.": "تم إنشاء {name}.",
  "An email with a link is on its way to {email}. It works for 7 days.": "رسالة برابط في طريقها إلى {email}. يعمل الرابط 7 أيام.",
  "Give {email} this one-time password. It is shown only now:": "أعطِ {email} كلمة المرور لمرة واحدة هذه. تظهر الآن فقط:",
  "No invitation was emailed: {why}.": "لم تُرسل دعوة: {why}.",
  "Next, the administrator turns on multi-user support in the web app (Settings, Multi-user support); that makes the organization's key in their browser.": "بعد ذلك يفعّل المسؤول دعم تعدد المستخدمين في تطبيق الويب (الإعدادات، دعم تعدد المستخدمين)، فيُنشأ مفتاح المؤسسة في متصفحه.",
  "{url} is set up. Its certificate is issued within a minute or two.": "تم إعداد {url}. تصدر شهادته خلال دقيقة أو دقيقتين.",
  "{host} does not point here yet ({why}). It is checked again every few minutes.": "{host} لا يشير إلى هذا الخادم بعد ({why}). يُعاد الفحص كل بضع دقائق.",
  "The web address was not set: {err}. Set it from the organization's page.": "لم يُضبط عنوان الويب: {err}. اضبطه من صفحة المؤسسة.",
  "The sign-in realm was not made: {err}. Try again from the organization's page.": "لم يُنشأ نطاق تسجيل الدخول: {err}. حاول مجددًا من صفحة المؤسسة.",
  "Open the organization": "فتح المؤسسة",
  "Who can create an account": "من يمكنه إنشاء حساب",
  "Open": "مفتوح",
  "Anyone who can reach the server can create an account.": "يمكن لأي شخص يصل إلى الخادم إنشاء حساب.",
  "Invite only": "بالدعوة فقط",
  "Only the addresses and domains below can create an account.": "يمكن فقط للعناوين والنطاقات أدناه إنشاء حساب.",
  "Closed": "مغلق",
  "Nobody can sign up. Organization admins can still add users.": "لا يمكن لأحد التسجيل. لا يزال بإمكان مسؤولي المؤسسات إضافة مستخدمين.",
  "Email is not set up on this server, so sign-up cannot check that people own the address they type. With invite only, anyone who knows an invited address could use it.": "البريد غير مُعدّ على هذا الخادم، لذا لا يمكن للتسجيل التحقق من ملكية العنوان. مع الدعوة فقط، يمكن لمن يعرف عنوانًا مدعوًا استخدامه.",
  "Invitations": "الدعوات",
  "name@example.com or @example.com": "name@example.com أو @example.com",
  "Invite": "دعوة",
  "No invitations": "لا توجد دعوات",
  "whole domain": "النطاق كاملًا",
  "one account": "حساب واحد",
  "Signed out": "تم تسجيل الخروج",
  "Request failed ({status})": "فشل الطلب ({status})",
  "Quick actions": "إجراءات سريعة",
  "Email": "البريد",
  "Export data": "تصدير البيانات",
  "Export the organization's data": "تصدير بيانات المؤسسة",
  "Everything the server keeps for it, still encrypted, as one .tar.gz: its rows and its files' encrypted blocks.": "كل ما يحفظه الخادم لها، مشفّرًا كما هو، في ملف ‎.tar.gz‎ واحد: سجلاتها والكتل المشفّرة لملفاتها.",
  "Suspends it now and deletes it with all its users, files, sign-in realm and web address after the grace period. Its owners are emailed the date.": "يوقفها الآن ويحذفها مع كل مستخدميها وملفاتها ونطاق الدخول وعنوانها بعد مهلة السماح. يُبلَّغ مالكوها بالتاريخ بالبريد.",
  "Days before it is deleted": "الأيام قبل الحذف",
  "Suspend and delete with all {n} users": "إيقاف وحذف مع كل المستخدمين ({n})",
  "Deleting on {date}": "تُحذف في {date}",
  "Scheduled for deletion": "مجدولة للحذف",
  "It is suspended and will be deleted on {date}, with all its users and files.": "إنها موقوفة وستُحذف في {date} مع كل مستخدميها وملفاتها.",
  "Not deleted: {error}": "لم تُحذف: {error}",
  "Cancel deletion": "إلغاء الحذف",
  "Delete now": "احذف الآن",
  "All messages": "كل الرسائل",
  "Failed": "فشلت",
  "Waiting": "بالانتظار",
  "Sent": "أُرسلت",
  "Search by recipient": "ابحث بالمستلم",
  "No messages": "لا توجد رسائل",
  "To": "إلى",
  "What": "الموضوع",
  "Send again": "أرسل مجددًا",
  "Send now": "أرسل الآن",
  "Discard": "تجاهل",
  "{n} tries": "{n} محاولات",
  "1 try": "محاولة واحدة",
  "next {time}": "التالية {time}",
  "sent {time}": "أُرسلت {time}",
  "This server has no email set up (SMTP). Messages wait here until it has.": "لم يُعدّ البريد (SMTP) على هذا الخادم. تنتظر الرسائل هنا حتى يُعدّ.",
  "Not sent: {error}. It will be tried again.": "لم تُرسل: {error}. ستُعاد المحاولة.",
  "{n} failed": "{n} فشلت",
  "{n} waiting": "{n} بالانتظار",
  "Confirm it is you": "أكّد أنك أنت",
  "Your password": "كلمة المرور الخاصة بك",
  "Optional on this development server.": "اختياري على خادم التطوير هذا.",
  "Reason": "السبب",
  "How you checked who asked, or a ticket number. It goes in the logs.": "كيف تحققت من هوية من طلب ذلك، أو رقم تذكرة. يُحفظ في السجلات.",
  "Reset password and app for {name}": "إعادة تعيين كلمة المرور والتطبيق لـ {name}",
  "Their password, authenticator app, sessions and tokens stop working, and they get a new setup code. Only do this once you know it is really them asking.": "تتوقف كلمة المرور وتطبيق المصادقة والجلسات والرموز عن العمل، ويحصل على رمز إعداد جديد. لا تفعل ذلك إلا بعد أن تتأكد أن الطلب منه فعلًا.",
  "Two-factor": "المصادقة الثنائية",
  "Authenticator app": "تطبيق مصادقة",
  "{n} security keys": "مفاتيح أمان: {n}",
  "None": "لا شيء",
  "Through the organization's identity provider": "عبر مزوّد هوية المؤسسة",
  "Reset two-factor": "إعادة تعيين المصادقة الثنائية",
  "Reset two-factor for {name}": "إعادة تعيين المصادقة الثنائية لـ {name}",
  "For someone who lost their phone or security key. This removes their authenticator app, recovery codes and security keys, and signs them out everywhere. Their password and files are not touched. People posing as a locked-out user are a common attack: check who is asking through a channel you already trust, such as a call back on a known number.": "لمن فقد هاتفه أو مفتاح الأمان. يزيل ذلك تطبيق المصادقة ورموز الاسترداد ومفاتيح الأمان، ويسجّل خروجه من كل مكان. لا تُمس كلمة المرور ولا الملفات. انتحال شخصية مستخدم فقد الوصول هجوم شائع: تحقق ممن يطلب ذلك عبر قناة تثق بها مسبقًا، كأن تعاود الاتصال برقم معروف.",
  "They were emailed about it.": "أُرسل إليه بريد بذلك.",
  "No email could reach them, so tell them yourself.": "لم يصل إليه أي بريد، فأبلغه بنفسك.",
  "Two-factor was removed from {name}. Their organization requires it, so their next sign-in can only set up a new one.": "أُزيلت المصادقة الثنائية من {name}. تشترطها مؤسسته، لذا لا يتيح تسجيل دخوله التالي إلا إعداد واحدة جديدة.",
  "Two-factor was removed from {name}. They can sign in with their password and set up a new one.": "أُزيلت المصادقة الثنائية من {name}. يمكنه الدخول بكلمة المرور وإعداد واحدة جديدة.",
  "Allowed networks": "الشبكات المسموح بها",
  "Enable {name}": "تفعيل {name}",
  "A token works without signing in until it expires, so keep it like a password.": "يعمل الرمز دون تسجيل دخول حتى تنتهي صلاحيته، فاحفظه كما تحفظ كلمة المرور.",
  "Disable {name}": "تعطيل {name}",
  "They can sign in again with their password and app.": "يمكنه تسجيل الدخول مجددًا بكلمة المرور والتطبيق.",
  "{name} can then do everything you can here. Their setup code is shown once.": "سيستطيع {name} بعدها فعل كل ما تفعله هنا. يظهر رمز الإعداد الخاص به مرة واحدة.",
  "On: its people can only reach the server from these networks.": "مفعّلة: لا يصل أفراد المؤسسة إلى الخادم إلا من هذه الشبكات.",
  "Off. The organization's administrators manage the list in their security settings.": "متوقفة. يدير مسؤولو المؤسسة القائمة من إعدادات الأمان لديهم.",
  "Guests too": "والضيوف أيضًا",
  "Turn off allowed networks": "إيقاف الشبكات المسموح بها",
  "Turn off allowed networks for {name}": "إيقاف الشبكات المسموح بها لـ {name}",
  "For an organization that locked itself out. Its people can then sign in from any network until an administrator turns the list back on. The list is kept, and its administrators are emailed.": "لمؤسسة أغلقت الباب على نفسها. يستطيع أفرادها بعدها الدخول من أي شبكة حتى يعيد أحد المسؤولين تشغيل القائمة. تبقى القائمة محفوظة، ويصل بريد إلى مسؤوليها.",
  "Allowed networks are off for {name}.": "أُوقفت الشبكات المسموح بها لـ {name}.",
  "Confirm": "تأكيد",
};

const prefs = {
  get lang() { return localStorage.getItem("vd-op-lang") || (navigator.language || "").startsWith("ar") && "ar" || "en"; },
  // Light until the operator picks a theme; a saved "auto" (Automatic) still follows the system.
  get theme() { return localStorage.getItem("vd-op-theme") || "light"; },
};

function t(s, vars) {
  let out = prefs.lang === "ar" && AR[s] !== undefined ? AR[s] : s;
  if (vars) out = out.replace(/\{(\w+)\}/g, (m, k) => (vars[k] !== undefined ? String(vars[k]) : m));
  return out;
}

// The brand colour (web/ledger/ledger-accents.css), on the sign-in screen and once signed in.
const OPERATOR_ACCENT = "graphite";
document.documentElement.dataset.accent = OPERATOR_ACCENT;

const darkQuery = window.matchMedia("(prefers-color-scheme: dark)");
darkQuery.addEventListener("change", () => { if (prefs.theme === "auto") applyPrefs(); });

function applyPrefs() {
  const lang = prefs.lang;
  document.documentElement.lang = lang;
  document.documentElement.dir = lang === "ar" ? "rtl" : "ltr";
  // Ledger's four themes (ledger-themes.css, a copy of the web apps' own); Automatic follows the system.
  const theme = prefs.theme;
  document.documentElement.dataset.theme = theme === "auto" ? (darkQuery.matches ? "dark" : "light") : theme;
  if ($("band-host")) $("band-host").textContent = location.hostname;
  for (const l of document.querySelectorAll(".ledger-lockup")) l.setAttribute("aria-label", "FSS " + t("Operator"));
  for (const n of document.querySelectorAll("[data-t]")) {
    if (!n.dataset.en) n.dataset.en = n.textContent;
    n.textContent = t(n.dataset.en);
  }
  for (const box of [$("prefs"), $("signin-prefs")]) fill(box, ...prefControls());
}

function prefControls() {
  const lang = el("select", { "aria-label": t("Language"), onchange: (ev) => { localStorage.setItem("vd-op-lang", ev.target.value); applyPrefs(); route(); } },
    el("option", { value: "en" }, "English"), el("option", { value: "ar" }, "عربي"));
  lang.value = prefs.lang;
  const theme = el("select", { "aria-label": t("Theme"), onchange: (ev) => { localStorage.setItem("vd-op-theme", ev.target.value); applyPrefs(); } },
    el("option", { value: "auto" }, t("Automatic")), el("option", { value: "light" }, t("Light")), el("option", { value: "dark" }, t("Dark")),
    el("option", { value: "hc" }, t("High contrast")), el("option", { value: "hc-dark" }, t("High contrast dark")));
  theme.value = prefs.theme;
  return [lang, theme];
}

// ---- Helpers ----------------------------------------------------------------

async function api(method, path, body) {
  const opts = { method, headers: { "X-Vaultdrive-Admin": "1" }, credentials: "same-origin" };
  if (body !== undefined) {
    opts.headers["Content-Type"] = "application/json";
    opts.body = JSON.stringify(body);
  }
  const res = await fetch(path, opts);
  const data = await res.json().catch(() => ({}));
  if (res.status === 401 && !publicPaths.includes(path)) {
    showSignin();
    throw new Error("Signed out");
  }
  if (!res.ok) throw new Error(data.Error || t("Request failed ({status})", { status: res.status }));
  return data;
}

// fill replaces node's children, skipping empty ones (null, false).
function fill(node, ...children) {
  node.replaceChildren(...children.flat().filter((c) => c !== null && c !== undefined && c !== false));
}

function el(tag, attrs, ...children) {
  const e = document.createElement(tag);
  for (const [k, v] of Object.entries(attrs || {})) {
    if (v === undefined || v === null || v === false) continue;
    if (k === "class") e.className = v;
    else if (k.startsWith("on")) e.addEventListener(k.slice(2), v);
    else e.setAttribute(k, v === true ? "" : v);
  }
  for (const c of children.flat()) if (c !== null && c !== undefined && c !== false) e.append(c);
  return e;
}

// Fill a translated sentence with elements: t("Give {email} ...", ...)
// with {email} replaced by a node.
function rich(s, nodes) {
  const parts = t(s).split(/(\{\w+\})/);
  return parts.map((p) => {
    const m = p.match(/^\{(\w+)\}$/);
    return m && nodes[m[1]] !== undefined ? nodes[m[1]] : p;
  });
}

const svg = (d) => {
  const s = document.createElementNS("http://www.w3.org/2000/svg", "svg");
  s.setAttribute("viewBox", "0 0 24 24");
  s.setAttribute("fill", "none");
  s.setAttribute("stroke", "currentColor");
  s.setAttribute("stroke-width", "1.6");
  s.setAttribute("stroke-linecap", "round");
  s.setAttribute("stroke-linejoin", "round");
  s.setAttribute("aria-hidden", "true");
  for (const part of d.split("|")) {
    const p = document.createElementNS("http://www.w3.org/2000/svg", "path");
    p.setAttribute("d", part);
    s.append(p);
  }
  return s;
};
const icons = {
  overview: "M4 13h6V4H4zM14 20h6v-9h-6zM4 20h6v-3H4zM14 7h6V4h-6z",
  orgs: "M4 20V6l8-3 8 3v14|M9 20v-4h6v4|M8 9h.01|M12 9h.01|M16 9h.01|M8 13h.01|M12 13h.01|M16 13h.01",
  users: "M16 19v-1a4 4 0 0 0-4-4H7a4 4 0 0 0-4 4v1|M9.5 10a3.5 3.5 0 1 0 0-7a3.5 3.5 0 0 0 0 7|M21 19v-1a4 4 0 0 0-3-3.9|M15 3.1a3.5 3.5 0 0 1 0 6.8",
  audit: "M9 4h6|M8 4H6a1 1 0 0 0-1 1v15a1 1 0 0 0 1 1h12a1 1 0 0 0 1-1V5a1 1 0 0 0-1-1h-2|M8.5 11h7|M8.5 15h5",
  signup: "M15 19v-1a4 4 0 0 0-4-4H7a4 4 0 0 0-4 4v1|M9 10a3.5 3.5 0 1 0 0-7a3.5 3.5 0 0 0 0 7|M19 8v6|M16 11h6",
  plus: "M12 5v14|M5 12h14",
  operators: "M12 3l7 3v5c0 4.5-3 8.5-7 10c-4-1.5-7-5.5-7-10V6z|M9.5 12l2 2l3.5-4",
  oplog: "M12 8v4l2.5 2.5|M12 21a9 9 0 1 0 0-18a9 9 0 0 0 0 18",
  mail: "M4 6h16v12H4z|M4 7l8 6l8-6",
};

const GiB = 1024 ** 3;
function size(n) {
  if (n < 1024) return n + " B";
  const units = ["KB", "MB", "GB", "TB", "PB"];
  let i = -1;
  do { n /= 1024; i++; } while (n >= 1024 && i < units.length - 1);
  return (n >= 100 ? n.toFixed(0) : n >= 10 ? n.toFixed(1) : n.toFixed(2)).replace(/\.0+$/, "") + " " + units[i];
}
const locale = () => (prefs.lang === "ar" ? "ar" : undefined);
const date = (s) => (s ? new Date(s * 1000).toLocaleDateString(locale(), { year: "numeric", month: "short", day: "numeric" }) : t("never"));
const when = (s) => (s ? new Date(s * 1000).toLocaleString(locale(), { dateStyle: "medium", timeStyle: "short" }) : "—");

function bar(used, max) {
  const pct = max > 0 ? Math.min(100, (used / max) * 100) : 100;
  const i = el("i", { class: pct >= 95 ? "full" : "" });
  i.style.width = pct + "%";
  return el("div", { class: "bar" }, i);
}

const chip = (text, kind) => el("span", { class: "chip " + (kind || "") }, text);

function card(title, extra, ...body) {
  return el("section", { class: "card" },
    el("div", { class: "head" }, el("div", { class: "title" }, el("h2", {}, title), extra || null)),
    el("div", { class: "body" }, ...body));
}

function field(label, input, hint) {
  return el("label", { class: "field" }, el("span", {}, label), input, hint ? el("span", { class: "hint" }, hint) : null);
}

function copyable(text) {
  const c = el("code", { class: "copy", title: t("Copy") }, text);
  c.addEventListener("click", () => { navigator.clipboard?.writeText(text); c.title = t("Copied"); });
  return c;
}

function debounce(fn, ms) {
  let tm;
  return (...a) => { clearTimeout(tm); tm = setTimeout(() => fn(...a), ms); };
}

function showError(msg) {
  const b = $("error");
  b.textContent = msg || "";
  b.hidden = !msg;
}
async function run(fn) {
  showError("");
  try { await fn(); } catch (e) { if (e.message !== "Signed out") showError(e.message); }
}

// A button that runs an action once at a time.
function action(label, fn, cls) {
  const b = el("button", { type: "button", class: cls || "" }, label);
  b.addEventListener("click", () => run(async () => {
    b.disabled = true;
    try { await fn(b); } finally { b.disabled = false; }
  }));
  return b;
}

function pager(res, st, reload) {
  if (res.Total <= res.PageSize) return null;
  const from = res.Offset + 1, to = Math.min(res.Offset + res.PageSize, res.Total);
  const prev = el("button", { class: "small", onclick: () => { st.offset = Math.max(0, st.offset - res.PageSize); run(reload); } }, t("Previous"));
  const next = el("button", { class: "small", onclick: () => { st.offset += res.PageSize; run(reload); } }, t("Next"));
  prev.disabled = res.Offset === 0;
  next.disabled = to >= res.Total;
  return el("div", { class: "pager" }, el("span", {}, t("{from}–{to} of {total}", { from, to, total: res.Total })), prev, next);
}

// ---- Shell, sign-in and routing -----------------------------------------

const pages = [
  ["overview", "Overview"], ["orgs", "Organizations", "Server"], ["users", "Users"], ["signup", "Sign-up"],
  ["mail", "Email", "Operations"], ["audit", "Audit log"],
  ["operators", "Operators", "Operator access"], ["oplog", "Operator log"],
];

// The count beside a sidebar entry, from the overview the console already has.
function navCount(p) {
  const o = state.overview;
  if (!o) return null;
  if (p === "orgs") return el("span", { class: "count" }, String(o.Organizations));
  if (p === "users") return el("span", { class: "count" }, String(o.Users));
  if (p === "mail" && o.Mail && o.Mail.failed) return el("span", { class: "count warn", title: t("{n} failed", { n: o.Mail.failed }) }, String(o.Mail.failed));
  return null;
}

// The sign-in page has three forms: sign-in, a setup code with a new
// password, and the authenticator app.
const forms = ["signin-form", "setup-form", "totp-form"];
function showForm(id) {
  for (const f of forms) $(f).hidden = f !== id;
  for (const p of document.querySelectorAll("#signin .error")) p.textContent = "";
  const first = $(id).querySelector("input");
  if (first) first.focus();
}

async function showSignin() {
  $("app").hidden = true;
  $("signin").hidden = false;
  showForm("signin-form");
  const st = await api("GET", "api/state").catch(() => ({}));
  $("no-operators").hidden = st.Operators !== false;
  $("signin-password-only").hidden = !st.PasswordOnly;
  $("op-code").required = !st.PasswordOnly;
}

const formError = (id, e) => { $(id).textContent = e.message; };

$("signin-form").addEventListener("submit", async (ev) => {
  ev.preventDefault();
  $("signin-error").textContent = "";
  try {
    await api("POST", "api/login", { Name: $("op-name").value, Password: $("op-password").value, Code: $("op-code").value });
    $("op-password").value = "";
    $("op-code").value = "";
    start();
  } catch (e) {
    $("op-code").value = "";
    formError("signin-error", e);
  }
});

$("to-setup").addEventListener("click", () => showForm("setup-form"));
for (const b of document.querySelectorAll("#signin .back")) b.addEventListener("click", () => showSignin());

$("setup-form").addEventListener("submit", async (ev) => {
  ev.preventDefault();
  if ($("su-password").value !== $("su-password2").value) {
    $("setup-error").textContent = t("The two passwords are not the same");
    return;
  }
  try {
    const res = await api("POST", "api/enroll", { SetupCode: $("su-code").value, Password: $("su-password").value });
    state.setupCode = $("su-code").value;
    $("su-password").value = $("su-password2").value = "";
    showForm("totp-form");
    $("totp-name").textContent = res.Name;
    $("totp-secret").textContent = res.Secret.replace(/(.{4})/g, "$1 ").trim();
    $("totp-uri").textContent = res.URI;
    $("op-name").value = res.Name;
    $("totp-skip").hidden = !res.PasswordOnly;
  } catch (e) { formError("setup-error", e); }
});

async function confirmSetup(code) {
  try {
    await api("POST", "api/enroll/confirm", { SetupCode: state.setupCode, Code: code });
    state.setupCode = "";
    $("totp-code").value = "";
    $("su-code").value = "";
    $("totp-secret").textContent = $("totp-uri").textContent = "";
    await showSignin();
    $("signin-error").textContent = t("Your account is ready. Sign in with it now.");
    $("op-password").focus();
  } catch (e) { formError("totp-error", e); }
}

$("totp-form").addEventListener("submit", (ev) => { ev.preventDefault(); confirmSetup($("totp-code").value); });
$("totp-skip").addEventListener("click", () => confirmSetup(""));

$("signout").addEventListener("click", async () => {
  await api("POST", "api/logout").catch(() => {});
  showSignin();
});

function start() {
  $("signin").hidden = true;
  $("app").hidden = false;
  api("GET", "api/me").then((me) => {
    $("whoami").textContent = t("Signed in as {name}", { name: me.Name });
    $("band-password-only").hidden = !me.PasswordOnly;
  }, () => {});
  route();
}

window.addEventListener("hashchange", route);

function go(hash) {
  if (location.hash === hash) route();
  else location.hash = hash;
}

function setPage(id, title, crumbs, actions) {
  if (this && this.dataset && this.dataset.seq !== String(routeSeq)) return; // a page opened since
  $("nav").replaceChildren(...pages.flatMap(([p, label, group]) => [
    group ? el("div", { class: "nav-group" }, t(group)) : null,
    el("a", { href: "#/" + p, class: p === id ? "on" : "", "aria-current": p === id ? "page" : null },
      svg(icons[p]), el("span", {}, t(label)), navCount(p)),
  ].filter(Boolean)));
  $("title").textContent = title;
  $("crumbs").replaceChildren(...(crumbs || []));
  $("top-actions").replaceChildren(...(actions || []));
  document.title = title + " · " + t("Operator console");
}

let routeSeq = 0;

async function route() {
  if ($("app").hidden) return;
  showError("");
  const parts = location.hash.replace(/^#\/?/, "").split("/");
  // Each visit renders into a page element of its own, put in place at once. A page still
  // loading when another is opened then finishes into its own, detached element, and its title
  // and sidebar are skipped (setPage), so it can no longer overwrite the page opened after it.
  const page = el("div", { id: "page", "data-seq": String(++routeSeq) });
  $("page").replaceWith(page);
  await run(async () => {
    state.overview = await api("GET", "api/overview");
    switch (parts[0]) {
      case "orgs":
        if (parts[1]) await orgPage(page, decodeURIComponent(parts[1]));
        else await orgsPage(page);
        break;
      case "users": await usersPage(page); break;
      case "audit": await auditPage(page); break;
      case "mail": await mailPage(page); break;
      case "signup": await signupPage(page); break;
      case "operators": await operatorsPage(page); break;
      case "oplog": await oplogPage(page); break;
      default: await overviewPage(page);
    }
  });
}

const newOrgButton = () => el("button", { class: "primary", onclick: openCreateOrg }, svg(icons.plus), t("Create organization"));

// ---- Overview ------------------------------------------------------------

async function overviewPage(page) {
  const o = state.overview;
  setPage.call(page, "overview", t("Overview"), null, [newOrgButton()]);
  const tile = (label, value, note) => el("div", { class: "tile" },
    el("div", { class: "label" }, label), el("div", { class: "value" }, value), note ? el("div", { class: "note" }, note) : null);
  const modes = { open: t("open"), invite: t("invite only"), closed: t("closed") };
  const audit = await api("GET", "api/audit?offset=0&q=");
  fill(page,
    el("div", { class: "tiles" },
      tile(t("Organizations served"), String(o.Organizations)),
      tile(t("Users in total"), String(o.Users), o.Suspended ? t("{n} suspended", { n: o.Suspended }) : null),
      tile(t("Stored"), size(o.UsedSpace), t("{size} allotted", { size: size(o.AllocatedSpace) })),
      tile(t("Sign-in sessions"), String(o.Sessions)),
      tile(t("Email"), o.MailConfigured ? (o.Mail && o.Mail.failed ? t("{n} failed", { n: o.Mail.failed }) : t("On")) : t("not set up"),
        o.Mail && o.Mail.waiting ? t("{n} waiting", { n: o.Mail.waiting }) : null),
      tile(t("Our sign-in"), o.SingleSignOnService ? t("On") : t("Off")),
      tile(t("Customer web addresses"), o.CustomerDomain ? "*." + o.CustomerDomain : t("not set up"),
        t("Sign-up is {mode}", { mode: modes[o.SignupMode] || o.SignupMode })),
      ktTile(tile, o.KeyTransparency)),
    el("section", { class: "card" },
      el("div", { class: "head" }, el("h2", {}, t("Recent activity")), el("a", { href: "#/audit" }, t("See all"))),
      el("div", { class: "body flush" }, auditTable(audit.Events.slice(0, 8)))));
}

// The web clients' key transparency stops, silently, 70 days after the CT log list they use
// was made (docs/key-transparency.md, "The CT log list"): say so well before.
function ktTile(tile, kt) {
  if (!kt) return null;
  if (!kt.ListTime) {
    return tile(t("Key transparency"), chip(t("No CT log list"), "bad"), t("The web apps stop checking keys 70 days after their build. See docs/key-transparency.md."));
  }
  const note = t("CT log list of {date}", { date: date(kt.ListTime) }) + (kt.LastFetchError ? " · " + t("Last fetch failed") : "");
  return tile(t("Key transparency"), kt.Stale ? chip(t("Stops on {date}", { date: date(kt.Cutoff) }), "bad") : t("On"), note);
}

// ---- Organizations list -------------------------------------------------

async function orgsPage(page) {
  setPage.call(page, "orgs", t("Organizations"), null, [newOrgButton()]);
  const search = el("input", { type: "search", placeholder: t("Search by name or ID"), value: state.orgs.q, "aria-label": t("Search by name or ID") });
  const holder = el("div", {});
  search.addEventListener("input", debounce(() => { state.orgs = { offset: 0, q: search.value.trim() }; run(load); }, 250));
  fill(page, el("section", { class: "card" }, el("div", { class: "toolbar" }, search), holder));
  async function load() {
    const q = new URLSearchParams({ offset: state.orgs.offset, q: state.orgs.q });
    const res = await api("GET", "api/organizations?" + q);
    if (!res.Organizations.length) { fill(holder, el("div", { class: "empty" }, t("No organizations yet"))); return; }
    fill(holder, 
      el("table", {},
        el("thead", {}, el("tr", {}, el("th", {}, t("Organization")), el("th", {}, t("Users")), el("th", {}, t("Storage")),
          el("th", { class: "wide" }, t("Owner")), el("th", { class: "wide" }, t("Created")))),
        el("tbody", {}, res.Organizations.map((o) => {
          const tr = el("tr", { class: "link" },
            el("td", {}, el("div", { class: "row" }, el("span", { class: "name" }, o.Name || t("(unnamed)")), o.DeleteTime ? chip(t("Deleting on {date}", { date: date(o.DeleteTime) }), "bad") : o.Suspended ? chip(t("Suspended"), "bad") : null)),
            el("td", {}, t("{used} of {max}", { used: o.Members, max: o.MaxMembers }), o.Invited ? el("div", { class: "sub" }, t("{n} invited", { n: o.Invited })) : null),
            el("td", {}, t("{used} of {max}", { used: size(o.UsedSpace), max: size(o.MaxSpace) }), bar(o.UsedSpace, o.MaxSpace)),
            el("td", { class: "wide" }, o.Owner || "—"),
            el("td", { class: "wide" }, date(o.CreateTime)));
          tr.addEventListener("click", () => go("#/orgs/" + encodeURIComponent(o.ID)));
          return tr;
        }))),
      pager(res, state.orgs, load));
  }
  await load();
}

// ---- One organization ----------------------------------------------------

async function orgPage(page, id) {
  const res = await api("GET", "api/organizations?" + new URLSearchParams({ offset: 0, q: id }));
  const o = res.Organizations.find((x) => x.ID === id);
  const back = el("a", { href: "#/orgs" }, t("Organizations"));
  if (!o) {
    setPage.call(page, "orgs", t("Organization not found."), [back]);
    fill(page, el("a", { href: "#/orgs" }, t("Back to organizations")));
    return;
  }
  const name = o.Name || t("(unnamed)");
  setPage.call(page, "orgs", name, [back, " / ", el("span", {}, name)], [o.DeleteTime ? chip(t("Deleting on {date}", { date: date(o.DeleteTime) }), "bad") : o.Suspended ? chip(t("Suspended"), "bad") : chip(t("Active"), "ok")]);
  const reload = () => orgPage(page, id);
  const tile = (label, value, extra) => el("div", { class: "tile" }, el("div", { class: "label" }, label), el("div", { class: "value" }, value), extra || null);
  const address = el("div", {}), signin = el("div", {}), limits = el("div", {}), danger = el("div", {}), invite = el("div", {}), networks = el("div", {});
  fill(page, 
    el("div", { class: "tiles" },
      tile(t("Members"), t("{used} of {max}", { used: o.Members, max: o.MaxMembers }), o.Invited ? el("div", { class: "note" }, t("{n} invited", { n: o.Invited })) : null),
      tile(t("Storage"), size(o.UsedSpace), el("div", {}, el("div", { class: "note" }, t("{used} of {max}", { used: size(o.UsedSpace), max: size(o.MaxSpace) })), bar(o.UsedSpace, o.MaxSpace))),
      tile(t("Owner"), el("span", { class: "sub" }, o.Owner || "—"), el("div", { class: "note" }, t("Created") + " " + date(o.CreateTime))),
      tile(t("ID"), el("span", { class: "sub" }, copyable(o.ID)))),
    el("div", { class: "stack" }, invite, address, signin, networks, limits, danger));
  // Sections load on their own, so a slow one (the certificate check) does
  // not hold up the rest.
  if (o.OwnerPending) run(() => inviteSection(o, invite, reload));
  run(() => addressSection(o, address, reload));
  run(() => signinSection(o, signin, reload));
  run(() => networksSection(o, networks, reload));
  limitsSection(o, limits, reload);
  dangerSection(o, danger, reload);
}

// The first administrator's invitation, which the operator sends by hand
// once the organization's setup looks right: nothing is emailed when the
// organization is made. While the web address does not work yet, a warning
// shows above the button, which then reads "Send anyway".
async function inviteSection(o, box, reload) {
  const path = "api/organizations/" + encodeURIComponent(o.ID);
  const send = async () => { await api("POST", path + "/invite"); await reload(); };
  if (o.InviteSentTime) {
    fill(box, card(t("Administrator's invitation"), chip(t("Sent"), "ok"),
      el("p", {}, t("Sent to {email} on {when}. The link works until {date}.", { email: o.Owner, when: when(o.InviteSentTime), date: date(o.InviteExpireTime) })),
      el("p", { class: "sub" }, t("Sending again emails a new link; the one sent before stops working.")),
      el("div", { class: "row" }, action(t("Send again"), send))));
    return;
  }
  const body = [el("p", {}, t("Nothing has been emailed to {email} yet. Check that the web address and sign-in are set up, then send the invitation. Its link works for 7 days from when it is sent.", { email: o.Owner }))];
  fill(box, card(t("Administrator's invitation"), chip(t("Not sent"), "warn"), ...body, el("p", { class: "muted" }, "…")));
  const cur = (await api("GET", path + "/domain").catch(() => ({}))).Domain;
  let why = "";
  if (cur && cur.Ours && !cur.Verified) why = t("the address does not point here.");
  else if (cur && cur.Ours && !(cur.Certificate && cur.Certificate.State === "valid")) why = t("its security certificate is not issued yet.");
  if (why) body.push(el("div", { class: "callout warn" }, el("p", {}, t("{url} does not work yet: {why} The link in the email may not open until it does.", { url: cur.DriveURL, why }))));
  body.push(el("div", { class: "row" }, action(why ? t("Send anyway") : t("Send invitation"), send, why ? "" : "primary")));
  fill(box, card(t("Administrator's invitation"), chip(t("Not sent"), "warn"), ...body));
}

// Web address: acme.<customer domain>, whose people use drive.acme... Its
// three steps: DNS, certificate, and the realm's sign-in addresses.
async function addressSection(o, box, reload) {
  const path = "api/organizations/" + encodeURIComponent(o.ID) + "/domain";
  fill(box, card(t("Web address"), null, el("p", { class: "muted" }, "…")));
  const res = await api("GET", path);
  const cur = res.Domain;
  const parent = res.CustomerParent || "";
  const status = !cur ? chip(t("Not set up")) : !cur.Verified ? chip(t("Waiting"), "warn")
    : cur.Certificate && cur.Certificate.State === "valid" ? chip(t("Working"), "ok") : chip(t("Waiting"), "warn");
  const body = [];
  if (!parent) {
    body.push(el("p", { class: "muted" }, t("This server has no domain for customer addresses (set VAULTDRIVE_PUBLIC_URL, or VAULTDRIVE_CUSTOMER_DOMAIN).")));
  } else if (cur && !cur.Ours) {
    body.push(el("div", { class: "callout warn" }, el("p", {}, t("This organization uses its own domain, {domain}. Customer domains are no longer offered: remove it and give it an address under {parent}.", { domain: cur.Domain, parent }))),
      el("div", { class: "row" }, action(t("Remove"), async () => { await api("DELETE", path); await reload(); }, "danger")));
  } else {
    const label = cur ? cur.Domain.slice(0, -(parent.length + 1)) : slug(o.Name || "");
    const input = el("input", { value: label, maxlength: "32", pattern: "[a-z0-9]([a-z0-9-]*[a-z0-9])?", "aria-label": t("Name"), required: true });
    const preview = el("span", { class: "hint" });
    const show = () => { preview.textContent = "https://drive." + (input.value || "<name>") + "." + parent; };
    input.addEventListener("input", show);
    show();
    body.push(el("p", { class: "muted" }, t("Give the organization its own address under {domain}. Its people then use drive.<name>.{domain} and see only their company's sign-in.", { domain: parent })));
    body.push(el("form", { class: "row", onsubmit: (ev) => { ev.preventDefault(); run(async () => {
      await api("PUT", path, { Domain: input.value.trim().toLowerCase() + "." + parent });
      await api("POST", path + "/check");
      await addressSection(o, box, reload);
    }); } },
      el("div", { class: "address" }, input, el("span", {}, "." + parent)),
      el("button", { type: "submit", class: cur ? "" : "primary" }, t("Save")),
      cur ? action(t("Check now"), async () => { await api("POST", path + "/check"); await addressSection(o, box, reload); }) : null,
      cur ? action(t("Remove"), async () => { await api("DELETE", path); await addressSection(o, box, reload); }, "danger") : null));
    body.push(preview);
    if (cur) {
      const cert = cur.Certificate;
      const dns = cur.Verified
        ? ["ok", "✓", t("Address points here"), cur.CheckTime ? t("Checked {when}.", { when: when(cur.CheckTime) }) : ""]
        : ["warn", "1", t("Address points here"), (cur.CheckTime ? cur.CheckError + " " : t("Not checked yet.") + " ") + t("Checked again every few minutes for a week.")];
      const certStep = !cur.Verified ? ["", "2", t("Security certificate"), t("Comes after the address points here.")]
        : cert && cert.State === "valid" ? ["ok", "✓", t("Security certificate"), t("Valid for every host until {date}.", { date: date(cert.Expires) })]
        : ["warn", "2", t("Security certificate"), t("Being issued. This usually takes a minute or two after the address points here.") +
          (cert && cert.Missing && cert.Missing.length < 11 ? " " + t("Missing for: {hosts}", { hosts: cert.Missing.join(", ") }) : "")];
      const signinStep = [cur.Verified ? "ok" : "", cur.Verified ? "✓" : "3", t("Sign-in follows"),
        state.overview.SingleSignOnService ? t("Their sign-in realm sends people back to this address.") : t("Without our sign-in, people sign in with a password at this address.")];
      body.push(el("ol", { class: "steps" }, [dns, certStep, signinStep].map(([k, n, title, text]) =>
        el("li", {}, el("span", { class: "dot " + k }, n), el("div", {}, el("b", {}, title), el("span", { class: "sub" }, text))))));
      if (cur.Verified) body.push(homeOnlyBlock(o, box, reload, cur, path));
      if (cur.Verified && cert && cert.State === "valid") {
        body.push(el("div", { class: "callout ok" }, el("p", {}, rich("People use {drive} and sign in at {account}.", {
          drive: el("a", { href: cur.DriveURL, target: "_blank", rel: "noopener" }, cur.DriveURL),
          account: el("a", { href: cur.SignInURL, target: "_blank", rel: "noopener" }, cur.SignInURL) }))));
      }
    }
  }
  fill(box, card(t("Web address"), status, ...body));
}

// Where the organization's people sign in (internal/server/org_home.go): the
// main address too until its own address is first used, then its own only,
// unless the operator opens the main address again for a few hours.
function homeOnlyBlock(o, box, reload, cur, path) {
  const again = () => addressSection(o, box, reload);
  const now = Date.now() / 1000;
  let chipEl, text, controls = null;
  if (!cur.HomeUsed) {
    chipEl = chip(t("Not used yet"), "warn");
    text = t("Until someone in the organization uses this address, its people can also sign in at the main address. After that they sign in here only, and the main address treats their accounts as unknown.");
  } else if (cur.MainUntil > now) {
    chipEl = chip(t("Main address allowed"), "warn");
    text = t("Its people can also sign in at the main address until {when}.", { when: when(cur.MainUntil) });
    controls = el("div", { class: "row" }, action(t("Close the main address now"), async () => { await api("DELETE", path + "/main-address"); await again(); }));
  } else {
    chipEl = chip(t("This address only"), "ok");
    text = t("Its people sign in at this address only. The main address treats their accounts as unknown.") + " " +
      t("If this address stops working, let them use the main address for a while. It is recorded in the audit log.");
    const hours = el("select", { "aria-label": t("Allow the main address") },
      [4, 24, 72, 168].map((n) => el("option", { value: String(n) }, t("for {n} hours", { n }))));
    hours.value = "24";
    controls = el("div", { class: "row" }, hours, action(t("Allow the main address"), async () => {
      await api("PUT", path + "/main-address", { Hours: Number(hours.value) });
      await again();
    }), action(t("Mark as not used yet"), async () => { await api("DELETE", path + "/home-used"); await again(); }));
  }
  return el("div", { class: "callout", "data-testid": "home-only" }, el("p", {}, el("b", {}, t("Where its people sign in")), " ", chipEl), el("p", { class: "sub" }, text), controls);
}

function slug(s) {
  return s.toLowerCase().normalize("NFKD").replace(/[^a-z0-9]+/g, "-").replace(/^-+|-+$/g, "").slice(0, 32).replace(/-+$/, "");
}

// Sign-in: the organization's realm in our single sign-on, and, folded
// away, an external OpenID Connect provider.
async function signinSection(o, box, reload) {
  const path = "api/organizations/" + encodeURIComponent(o.ID) + "/realm";
  const [res, sso] = await Promise.all([api("GET", path), api("GET", "api/organizations/" + encodeURIComponent(o.ID) + "/sso")]);
  const body = [];
  let status = chip(t("Not set up"));
  const out = el("div", {});
  if (res.Realm) {
    const r = res.Realm;
    status = r.SyncError ? chip(t("Needs attention"), "bad") : chip(t(r.Attached ? "Customer's realm {name}" : "Realm {name}", { name: r.Name }), "ok");
    body.push(el("dl", { class: "kv" },
      el("dt", {}, t("People")), el("dd", {}, String(r.Members)),
      el("dt", {}, t("Deactivated")), el("dd", {}, String(r.Deactivated)),
      el("dt", {}, t("Last sync")), el("dd", {}, r.SyncTime ? when(r.SyncTime) : t("not yet")),
      r.AdminGroup ? [el("dt", {}, t("Admin group")), el("dd", {}, r.AdminGroup + " · " + t("administrators: {n}", { n: r.GroupAdmins }))] : null,
      r.TeamGroup ? [el("dt", {}, t("Team group")), el("dd", {}, r.TeamGroup + " · " + t("teams: {n}", { n: r.Teams }))] : null,
      r.StorageGroup ? [el("dt", {}, t("Storage group")), el("dd", {}, r.StorageGroup)] : null,
      r.TwoFactor !== undefined && !r.Attached ? [el("dt", {}, t("Two-factor required")), el("dd", {}, r.TwoFactor ? t("On") : t("Off"))] : null));
    if (r.SyncError) body.push(el("div", { class: "callout bad" }, el("p", {}, t("Last sync failed: {err}", { err: r.SyncError }))));
    body.push(el("div", { class: "row" },
      r.ConsoleURL ? el("a", { href: r.ConsoleURL, target: "_blank", rel: "noopener" }, el("button", { type: "button" }, t("Open console"))) : null,
      action(t("Sync now"), async () => {
        const s = await api("POST", path + "/sync");
        await signinSection(o, box, reload);
        box.querySelector(".body").append(el("p", { class: "sub" }, t("Synced: {d} deactivated, {r} reactivated, {p} made administrators, {m} no longer administrators.",
          { d: s.Deactivated, r: s.Reactivated, p: s.Promoted || 0, m: s.Demoted || 0 }) + " " +
          t("Roles changed: {c}. Teams changed: {k}.", { c: s.RolesChanged || 0, k: s.TeamsChanged || 0 })));
      }),
      r.TwoFactor !== undefined && !r.Attached ? action(r.TwoFactor ? t("Stop requiring two-factor") : t("Require two-factor"), async () => {
        await api("PUT", path, { TwoFactor: !r.TwoFactor });
        await signinSection(o, box, reload);
      }) : null));
    // The realm groups that set Drive roles and make teams.
    const groupInput = (value, placeholder, label) => el("input", { value: value || "", placeholder, "aria-label": t(label) });
    const owner = groupInput(r.AdminGroup, "drive-admins", "Admin group");
    const users = groupInput(r.UserAdminGroup, "drive-user-admins", "User Admin group");
    const security = groupInput(r.SecurityAdminGroup, "drive-security-admins", "Security Admin group");
    const teams = groupInput(r.TeamGroup, "drive-teams", "Team group");
    const storage = groupInput(r.StorageGroup, "drive-storage", "Storage group");
    body.push(el("form", { class: "stack", onsubmit: (ev) => { ev.preventDefault(); run(async () => {
      await api("PUT", path, { AdminGroup: owner.value.trim(), UserAdminGroup: users.value.trim(), SecurityAdminGroup: security.value.trim(), TeamGroup: teams.value.trim(), StorageGroup: storage.value.trim() });
      await signinSection(o, box, reload);
    }); } },
      el("div", { class: "fields" }, field(t("Admin group"), owner), field(t("User Admin group"), users), field(t("Security Admin group"), security), field(t("Team group"), teams), field(t("Storage group"), storage)),
      el("div", { class: "row" }, el("button", { type: "submit" }, t("Set the realm groups")))));
    body.push(el("p", { class: "hint" }, t("Top-level groups of the realm. Members of a role group get that role within a minute (the admin group: Owner), and leaving it removes it. Each subgroup of the team group is a read-only team. Each subgroup of the storage group named after a storage tier puts its members on that tier. Empty: chosen in the web app.")));
    const email = el("input", { type: "email", placeholder: "name@" + ((o.Owner || "").split("@")[1] || "acme.com"), "aria-label": t("Realm user") });
    if (r.Attached) body.push(el("p", { class: "muted" }, t("This realm is the customer's own: its users, passwords and two-factor are managed where the realm is run, not from here.")));
    else body.push(el("form", { class: "row", onsubmit: (ev) => { ev.preventDefault(); run(async () => {
      const a = await api("POST", path + "/admin", { Email: email.value });
      fill(out, el("div", { class: "callout" }, el("p", {},
        t(a.Created ? "New realm user {email}:" : "New temporary password for {email}:", { email: a.AdminEmail }), " ",
        el("code", { class: "secret" }, a.TemporaryPassword), " ", el("span", { class: "sub" }, t("Shown only now.")))));
    }); } }, field(t("Realm user"), email), el("button", { type: "submit" }, t("Reset password or add user"))));
    body.push(out);
    const confirmRealm = el("input", { placeholder: r.Name, "aria-label": t("Type {name} to confirm", { name: r.Name }) });
    body.push(el("details", { class: "advanced" }, el("summary", {}, t(r.Attached ? "Detach the realm" : "Delete the realm")),
      el("p", { class: "muted" }, t(r.Attached ? "The realm and its users stay; only Drive's client is removed from it. Its people can no longer sign in to Drive until it is attached again."
        : "Its people can no longer sign in until it is made again. Their files stay.")),
      el("form", { class: "row", onsubmit: (ev) => { ev.preventDefault(); run(async () => {
        await api("DELETE", path + "?confirm=" + encodeURIComponent(confirmRealm.value.trim()));
        await signinSection(o, box, reload);
      }); } }, field(t("Type {name} to confirm", { name: r.Name }), confirmRealm), el("button", { type: "submit", class: "danger" }, t(r.Attached ? "Detach the realm" : "Delete the realm")))));
  } else if (res.Available) {
    const domain = el("input", { placeholder: "acme.com", required: true, "aria-label": t("Email domain") });
    const realm = el("input", { placeholder: slug(o.Name || "") || "acme", "aria-label": t("Realm name (optional)") });
    const admin = el("input", { type: "email", placeholder: o.Owner || "", "aria-label": t("First user (default: the owner)") });
    const twoFactor = el("input", { type: "checkbox", checked: true });
    body.push(el("p", { class: "muted" }, t("Give this organization its own realm in our single sign-on. Its people sign in there; you set the password rules and two-factor.")));
    body.push(el("form", { class: "stack", onsubmit: (ev) => { ev.preventDefault(); run(async () => {
      const r = await api("POST", path, { EmailDomain: domain.value, Realm: realm.value, AdminEmail: admin.value, TwoFactor: twoFactor.checked });
      await signinSection(o, box, reload);
      box.querySelector(".body").prepend(realmCreated(r));
    }); } },
      el("div", { class: "fields" }, field(t("Email domain"), domain), field(t("Realm name (optional)"), realm), field(t("First user (default: the owner)"), admin)),
      el("p", { class: "sub" }, t("The email domain is that of the company's staff, such as acme.com: everyone with an address on it signs in through this realm. The first user signs in to Drive; your team keeps running the realm.")),
      el("div", { class: "row" }, el("label", { class: "check" }, twoFactor, t("Two-factor for everyone")), el("span", { class: "spacer" }),
        el("button", { type: "submit", class: "primary" }, t("Create realm")))));
    body.push(attachRealm(o, path, () => signinSection(o, box, reload)));
  } else {
    body.push(el("p", { class: "muted" }, t("Our single sign-on is not set up on this server (VAULTDRIVE_KEYCLOAK_URL).")));
  }
  body.push(ssoDetails(o, sso, !!res.Realm, () => signinSection(o, box, reload)));
  fill(box, card(t("Sign-in"), status, ...body));
}

// A realm we already run for the customer's other apps: only Drive's client
// is added to it.
function attachRealm(o, path, redraw) {
  const realm = el("input", { required: true, placeholder: "demo-customer", "aria-label": t("Realm") });
  const domains = el("input", { placeholder: "gmail.com outlook.com", "aria-label": t("Email domains it signs in") });
  const domain = el("input", { placeholder: "acme.com", "aria-label": t("Or one email domain they own") });
  const group = el("input", { placeholder: "drive-admins", "aria-label": t("Admin group (optional)") });
  return el("details", { class: "advanced" }, el("summary", {}, t("Attach a realm that already exists")),
    el("p", { class: "muted" }, t("For a customer whose realm we already run for their other apps. Only Drive's client is added to it; its users and settings are never changed.")),
    el("form", { class: "stack", onsubmit: (ev) => { ev.preventDefault(); run(async () => {
      await api("POST", path + "/attach", { Realm: realm.value.trim(), RealmDomains: domains.value, EmailDomain: domain.value.trim(), AdminGroup: group.value.trim() });
      await redraw();
    }); } },
      el("div", { class: "fields" }, field(t("Realm"), realm), field(t("Email domains it signs in"), domains), field(t("Or one email domain they own"), domain), field(t("Admin group (optional)"), group)),
      el("p", { class: "hint" }, t("With shared domains such as gmail.com, people sign in at the organization's own web address only. With one domain they own, they can sign in anywhere.")),
      el("div", { class: "row" }, el("span", { class: "spacer" }), el("button", { type: "submit", class: "primary" }, t("Attach realm")))));
}

function realmCreated(r) {
  return el("div", { class: "callout ok" },
    el("b", {}, t("Sign-in realm {realm} is ready.", { realm: r.Realm })),
    el("p", {}, t("Give {email} this temporary password. It is shown only now:", { email: r.AdminEmail }), " ",
      el("code", { class: "secret" }, r.TemporaryPassword)),
    el("ol", {},
      el("li", {}, t("First they open the invitation email, choose their Drive password, and turn on Multi-user support in Settings. That makes the organization's encryption key in their browser.")),
      el("li", {}, t("From then on they sign in through the company sign-in with this password, and choose a new one. Their Drive password stays as the backup password that unlocks their keys on a new browser.")),
      r.TwoFactor ? el("li", {}, t("They set up an authenticator app (two-factor is on).")) : null,
      el("li", {}, t("They add their people in Drive's Users page, with addresses on {domain}.", { domain: r.EmailDomain }))));
}

// An external OpenID Connect provider. With our realm it shows what the
// realm set up; the secret is never sent back.
function ssoDetails(o, res, hasRealm, redraw) {
  const path = "api/organizations/" + encodeURIComponent(o.ID) + "/sso";
  const cur = res.SSO || {};
  const domain = el("input", { value: cur.Domain || "", placeholder: "example.com", "aria-label": t("Email domain") });
  const realmDomains = el("input", { value: (cur.RealmDomains || []).join(" "), placeholder: "gmail.com outlook.com", "aria-label": t("Email domains it signs in") });
  const matchBy = el("select", { "aria-label": t("Match people") },
    el("option", { value: "domain" }, t("by email domain, anywhere")), el("option", { value: "realm" }, t("on its own web address only")));
  matchBy.value = cur.MatchBy || "domain";
  const domainField = field(t("Email domain"), domain), realmDomainsField = field(t("Email domains it signs in"), realmDomains);
  const showMatch = () => { domainField.hidden = matchBy.value === "realm"; realmDomainsField.hidden = matchBy.value !== "realm"; };
  matchBy.addEventListener("change", showMatch);
  showMatch();
  const issuer = el("input", { value: cur.Issuer || "", placeholder: "https://keycloak.example.com/realms/acme", "aria-label": t("Issuer URL") });
  const client = el("input", { value: cur.ClientID || "", placeholder: "vaultdrive", "aria-label": t("Client ID") });
  const secret = el("input", { type: "password", autocomplete: "off", placeholder: res.SSO ? t("unchanged") : "", "aria-label": t("Client secret") });
  const save = (enabled) => run(async () => {
    const byRealm = matchBy.value === "realm";
    await api("PUT", path, { MatchBy: matchBy.value, Domain: byRealm ? "" : domain.value, RealmDomains: byRealm ? realmDomains.value : "",
      Issuer: issuer.value, ClientID: client.value, ClientSecret: secret.value, Enabled: enabled });
    await redraw();
  });
  const status = !res.SSO ? t("Not set up.") : cur.MatchBy === "realm"
    ? t("{state} for addresses on {domains}, on the organization's own web address · {n} people sign in this way.",
      { state: cur.Enabled ? t("On") : t("Off"), domains: (cur.RealmDomains || []).join(", "), n: cur.Members })
    : t("{state} for addresses on {domain} · {n} people sign in this way.",
      { state: cur.Enabled ? t("On") : t("Off"), domain: cur.Domain, n: cur.Members });
  const d = el("details", { class: "advanced" },
    el("summary", {}, hasRealm ? t("External identity provider") : t("Use the customer's own identity provider instead (advanced)")),
    el("div", { class: "stack" },
      el("p", { class: "sub" }, status),
      el("form", { class: "stack", onsubmit: (ev) => { ev.preventDefault(); save(true); } },
        el("div", { class: "fields" }, field(t("Match people"), matchBy), domainField, realmDomainsField, field(t("Issuer URL"), issuer), field(t("Client ID"), client), field(t("Client secret"), secret)),
        el("p", { class: "hint" }, rich("In the provider, register a confidential client with the redirect URI {uri}.", { uri: copyable(res.CallbackURL || res.CallbackPath || "") })),
        el("div", { class: "row" },
          el("button", { type: "submit" }, res.SSO && cur.Enabled ? t("Save") : t("Turn on")),
          res.SSO && cur.Enabled ? el("button", { type: "button", onclick: () => save(false) }, t("Turn off")) : null,
          res.SSO ? action(t("Remove"), async () => { await api("DELETE", path); await redraw(); }, "danger") : null))));
  const notReady = res.SSO && !res.Ready
    ? el("div", { class: "callout warn" }, el("p", {}, t("The organization's administrator still has to turn on multi-user support in the web app (Settings, Multi-user support) before new people can join."))) : null;
  return el("div", { class: "stack" }, notReady, d);
}

function limitsSection(o, box, reload) {
  const space = el("input", { type: "number", min: "1", step: "1", placeholder: t("default"),
    value: o.CustomLimits.MaxSpace ? String(Math.round(o.MaxSpace / GiB)) : "", "aria-label": t("Storage, GB") });
  const seats = el("input", { type: "number", min: "1", step: "1", placeholder: t("default"),
    value: o.CustomLimits.MaxMembers ? String(o.MaxMembers) : "", "aria-label": t("Most users") });
  fill(box, card(t("Limits"), null,
    el("form", { class: "stack", onsubmit: (ev) => { ev.preventDefault(); run(async () => {
      await api("PUT", "api/organizations/" + encodeURIComponent(o.ID) + "/limits", {
        MaxSpace: Math.round(Number(space.value || 0) * GiB), MaxMembers: Math.round(Number(seats.value || 0)) });
      await reload();
    }); } },
      el("div", { class: "fields" }, field(t("Storage, GB"), space), field(t("Most users"), seats)),
      el("p", { class: "hint" }, t("Leave a field empty to use the server's default. Storage is what the organization's admins share out among its users.")),
      el("div", { class: "row" }, el("button", { type: "submit", class: "primary" }, t("Save")),
        el("button", { type: "button", onclick: () => { state.users = { offset: 0, q: o.ID }; go("#/users"); } }, t("Show users"))))));
}

// The organization's allowed networks, read only, with the way out for an
// organization that locked itself out (docs/org-networks.md).
async function networksSection(o, box, reload) {
  const n = await api("GET", "api/organizations/" + encodeURIComponent(o.ID) + "/networks");
  const name = o.Name || o.ID;
  if (!n.Enabled) {
    fill(box, card(t("Allowed networks"), chip(t("Off")), el("p", { class: "muted" }, t("Off. The organization's administrators manage the list in their security settings."))));
    return;
  }
  fill(box, card(t("Allowed networks"), chip(t("On"), "warn"),
    el("p", { class: "muted" }, t("On: its people can only reach the server from these networks."), n.IncludeGuests ? " " + t("Guests too") + "." : ""),
    el("ul", { class: "plain" }, n.Networks.map((x) => el("li", {}, el("code", {}, x.CIDR), x.Label ? el("span", { class: "sub" }, " " + x.Label) : null))),
    el("div", { class: "row" }, action(t("Turn off allowed networks"), () => confirmDialog({
      title: t("Turn off allowed networks for {name}", { name }),
      text: t("For an organization that locked itself out. Its people can then sign in from any network until an administrator turns the list back on. The list is kept, and its administrators are emailed."),
      button: t("Turn off allowed networks"),
      run: async (body) => {
        await api("DELETE", "api/organizations/" + encodeURIComponent(o.ID) + "/networks", body);
        await reload();
        return t("Allowed networks are off for {name}.", { name });
      },
    }), "danger"))));
}

// Export, suspend and delete (docs/admin.md, "Export and delete an
// organization"). Deleting is scheduled: the organization is suspended for
// a grace period, then deleted, unless the operator cancels.
function dangerSection(o, box, reload) {
  const id = encodeURIComponent(o.ID);
  const want = o.Name || o.ID;
  const confirm = el("input", { placeholder: t("Type {name} to confirm", { name: want }), "aria-label": t("Type {name} to confirm", { name: want }) });
  const deleteNow = !!o.DeleteTime;
  const del = el("button", { type: "button", class: "danger solid" },
    deleteNow ? t("Delete now") : t("Suspend and delete with all {n} users", { n: o.Members }));
  del.disabled = true;
  confirm.addEventListener("input", () => { del.disabled = confirm.value.trim().toLowerCase() !== want.toLowerCase(); });
  const days = el("input", { type: "number", min: "1", max: "90", value: "7", "aria-label": t("Days before it is deleted") });
  days.style.width = "72px";
  del.addEventListener("click", () => run(async () => {
    del.disabled = true;
    if (deleteNow) {
      await api("DELETE", "api/organizations/" + id + "?confirm=" + encodeURIComponent(confirm.value.trim()));
      go("#/orgs");
      return;
    }
    await api("POST", "api/organizations/" + id + "/deletion", { Confirm: confirm.value.trim(), GraceDays: Math.round(Number(days.value || 7)) });
    await reload();
  }));
  const exportLink = el("a", { class: "button", href: "api/organizations/" + id + "/export", download: "" }, t("Export data"));
  const item = (title, text, ...controls) => el("div", { class: "item" }, el("div", {}, el("b", {}, title), el("p", { class: "sub" }, text)), el("div", { class: "row" }, ...controls));
  fill(box, el("section", { class: "card danger-zone" },
    el("div", { class: "head" }, el("h2", {}, t("Suspend or delete"))),
    el("div", { class: "body" },
      item(t("Export the organization's data"), t("Everything the server keeps for it, still encrypted, as one .tar.gz: its rows and its files' encrypted blocks."), exportLink),
      el("div", { class: "divider" }),
      deleteNow ? null : item(t("Suspend the organization"), t("Its people cannot sign in until you unsuspend it. Nothing is deleted."),
        o.Suspended
          ? action(t("Unsuspend all users"), async () => { await api("POST", "api/organizations/" + id + "/unsuspend"); await reload(); })
          : action(t("Suspend"), async () => { await api("POST", "api/organizations/" + id + "/suspend"); await reload(); }, "danger")),
      deleteNow ? null : el("div", { class: "divider" }),
      deleteNow
        ? el("div", {},
          item(t("Scheduled for deletion"), t("It is suspended and will be deleted on {date}, with all its users and files.", { date: when(o.DeleteTime) }),
            action(t("Cancel deletion"), async () => { await api("DELETE", "api/organizations/" + id + "/deletion"); await reload(); })),
          o.DeleteError ? el("p", { class: "sub bad" }, t("Not deleted: {error}", { error: o.DeleteError })) : null,
          el("div", { class: "divider" }),
          item(t("Delete the organization"), t("Deletes it with all its users, files, sign-in realm and web address. This cannot be undone."), confirm, del))
        : item(t("Delete the organization"), t("Suspends it now and deletes it with all its users, files, sign-in realm and web address after the grace period. Its owners are emailed the date."),
          confirm, days, el("span", { class: "sub" }, t("Days before it is deleted")), del))));
}

// ---- Confirm who you are ---------------------------------------------------

// confirmDialog asks for the operator's password and a fresh authenticator code
// (and a reason, with reason: true) before an action that takes a protection off
// someone. run gets the body to send; what it returns is shown, or the dialog closes.
async function confirmDialog({ title, text, button, reason, run: act }) {
  const dlg = $("dialog");
  const me = await api("GET", "api/me");
  const password = el("input", { type: "password", required: true, autocomplete: "current-password" });
  const code = el("input", { inputmode: "numeric", autocomplete: "one-time-code", pattern: "[0-9 ]{6,7}", required: !me.PasswordOnly });
  const why = reason ? el("input", { required: true, maxlength: "200" }) : null;
  const close = () => dlg.close();
  const submit = el("button", { type: "submit", class: "danger solid" }, button);
  const form = el("form", { onsubmit: (ev) => { ev.preventDefault(); go(); } },
    el("div", { class: "head" }, el("h2", {}, title), el("button", { type: "button", class: "ghost", onclick: close, "aria-label": t("Close") }, "✕")),
    el("div", { class: "body" },
      el("p", {}, text),
      why ? field(t("Reason"), why, t("How you checked who asked, or a ticket number. It goes in the logs.")) : null,
      el("h3", {}, t("Confirm it is you")),
      el("div", { class: "fields" }, field(t("Your password"), password),
        field(t("Code from your authenticator app"), code, me.PasswordOnly ? t("Optional on this development server.") : null))),
    el("div", { class: "foot" }, el("button", { type: "button", onclick: close }, t("Cancel")), submit));
  fill(dlg, form);
  dlg.showModal();
  (why || password).focus();
  async function go() {
    submit.disabled = true;
    try {
      const body = { Password: password.value, Code: code.value.replace(/\s/g, "") };
      if (why) body.Reason = why.value.trim();
      const done = await act(body);
      if (!done) { close(); return; }
      fill(dlg, el("div", {},
        el("div", { class: "head" }, el("h2", {}, title)),
        el("div", { class: "body" }, el("div", { class: "callout ok" }, el("p", {}, done))),
        el("div", { class: "foot" }, el("button", { type: "button", class: "primary", onclick: close }, t("Done")))));
    } catch (e) {
      submit.disabled = false;
      password.value = code.value = "";
      if (e.message !== "Signed out") showDialogError(form, e.message);
    }
  }
}

// ---- Create organization -------------------------------------------------

function openCreateOrg() {
  const dlg = $("dialog");
  const o = state.overview || {};
  const name = el("input", { required: true, maxlength: "40", placeholder: "Acme" });
  const sub = el("input", { maxlength: "32", pattern: "[a-z0-9]([a-z0-9-]*[a-z0-9])?", placeholder: "acme" });
  const email = el("input", { type: "email", required: true, placeholder: "admin@acme.com" });
  const admin = el("input", { maxlength: "100" });
  const seats = el("input", { type: "number", min: "1", step: "1", placeholder: t("default") });
  const space = el("input", { type: "number", min: "1", step: "1", placeholder: t("default") });
  const domain = el("input", { placeholder: "acme.com", maxlength: "253" });
  const twoFactor = el("input", { type: "checkbox", checked: true });
  const invite = el("input", { type: "checkbox", checked: true });
  let subEdited = false;
  sub.addEventListener("input", () => { subEdited = true; });
  name.addEventListener("input", () => { if (!subEdited) sub.value = slug(name.value); });
  email.addEventListener("input", () => { if (!domain.dataset.edited) domain.value = (email.value.split("@")[1] || ""); });
  domain.addEventListener("input", () => { domain.dataset.edited = "1"; });
  const close = () => dlg.close();
  const submit = el("button", { type: "submit", class: "primary" }, t("Create"));
  const form = el("form", { onsubmit: (ev) => { ev.preventDefault(); createOrg(); } },
    el("div", { class: "head" }, el("h2", {}, t("Create organization")), el("button", { type: "button", class: "ghost", onclick: close, "aria-label": t("Close") }, "✕")),
    el("div", { class: "body" },
      el("div", { class: "fields" }, field(t("Organization name"), name), o.CustomerDomain ? field(t("Web address"),
        el("div", { class: "address" }, sub, el("span", {}, "." + o.CustomerDomain))) : null),
      el("div", { class: "fields" }, field(t("First administrator's email"), email), field(t("Administrator's name (optional)"), admin)),
      el("div", { class: "fields" }, field(t("Users (seats)"), seats), field(t("Storage for the organization, GB"), space)),
      o.SingleSignOnService ? el("div", { class: "stack" },
        field(t("Email domain for our sign-in"), domain, t("Optional. People with addresses on it sign in through the organization's own realm.")),
        el("label", { class: "check" }, twoFactor, t("Two-factor for everyone"))) : null,
      el("label", { class: "check" }, invite, t("Invite the administrator by email to choose their own password (you send it from the organization's page)")),
      el("p", { class: "hint" }, t("Leave users or storage empty to use the server's default."))),
    el("div", { class: "foot" }, el("button", { type: "button", onclick: close }, t("Cancel")), submit));
  fill(dlg, form);
  dlg.showModal();
  name.focus();

  async function createOrg() {
    submit.disabled = true;
    submit.textContent = t("Creating…");
    const result = [];
    let res;
    // The web address is set with the organization, so the invitation's
    // link and the realm's sign-in addresses use it.
    const base = o.CustomerDomain && sub.value.trim() ? sub.value.trim().toLowerCase() + "." + o.CustomerDomain : "";
    try {
      res = await api("POST", "api/organizations", { Name: name.value, AdminEmail: email.value, AdminName: admin.value,
        MaxMembers: Math.round(Number(seats.value || 0)), MaxSpace: Math.round(Number(space.value || 0) * GiB),
        Invite: invite.checked ? undefined : false, Domain: base || undefined });
    } catch (e) {
      submit.disabled = false;
      submit.textContent = t("Create");
      showDialogError(form, e.message);
      return;
    }
    result.push(el("div", { class: "callout ok" }, el("b", {}, t("{name} is created.", { name: res.Name })),
      res.Invited && !res.InviteSent ? el("p", {}, t("Nothing is emailed yet. Once its web address and sign-in look right, send {email} the invitation from the organization's page.", { email: res.AdminEmail }))
      : res.Invited ? el("p", {}, t("An email with a link is on its way to {email}. It works for 7 days.", { email: res.AdminEmail }))
        : el("p", {}, t("Give {email} this one-time password. It is shown only now:", { email: res.AdminEmail }), " ", el("code", { class: "secret" }, res.TemporaryPassword)),
      res.InviteUnavailable && invite.checked ? el("p", { class: "sub" }, t("No invitation was emailed: {why}.", { why: res.InviteUnavailable })) : null,
      el("p", { class: "sub" }, t("Next, the administrator turns on multi-user support in the web app (Settings, Multi-user support); that makes the organization's key in their browser."))));
    const orgPath = "api/organizations/" + encodeURIComponent(res.ID);
    if (base) {
      if (res.DomainError) {
        result.push(el("div", { class: "callout bad" }, el("p", {}, t("The web address was not set: {err}. Set it from the organization's page.", { err: res.DomainError }))));
      } else if (res.DomainVerified) {
        result.push(el("div", { class: "callout" }, el("p", {}, t("{url} is set up. Its certificate is issued within a minute or two.", { url: "https://drive." + base }))));
      } else {
        const d = (await api("GET", orgPath + "/domain?certificate=0").catch(() => ({}))).Domain || {};
        result.push(el("div", { class: "callout warn" }, el("p", {}, t("{host} does not point here yet ({why}). It is checked again every few minutes.", { host: "drive." + base, why: d.CheckError || "" }))));
      }
    }
    if (o.SingleSignOnService && domain.value.trim()) {
      try {
        const realm = await api("POST", orgPath + "/realm", { EmailDomain: domain.value.trim(), AdminName: admin.value, TwoFactor: twoFactor.checked });
        result.push(realmCreated(realm));
      } catch (e) {
        result.push(el("div", { class: "callout bad" }, el("p", {}, t("The sign-in realm was not made: {err}. Try again from the organization's page.", { err: e.message }))));
      }
    }
    fill(dlg, el("div", {},
      el("div", { class: "head" }, el("h2", {}, t("{name} is created.", { name: res.Name }))),
      el("div", { class: "body" }, ...result),
      el("div", { class: "foot" }, el("button", { type: "button", class: "primary", onclick: () => { dlg.close(); go("#/orgs/" + encodeURIComponent(res.ID)); } }, t("Open the organization")))));
  }
}

function showDialogError(form, msg) {
  let e = form.querySelector(".dialog-error");
  if (!e) {
    e = el("div", { class: "callout bad dialog-error", role: "alert" });
    form.querySelector(".body").prepend(e);
  }
  fill(e, el("p", {}, msg));
}

// ---- Users ----------------------------------------------------------------

async function usersPage(page) {
  setPage.call(page, "users", t("Users"));
  const search = el("input", { type: "search", placeholder: t("Search by name or email"), value: state.users.q, "aria-label": t("Search by name or email") });
  const holder = el("div", {});
  search.addEventListener("input", debounce(() => { state.users = { offset: 0, q: search.value.trim() }; run(load); }, 250));
  fill(page, el("section", { class: "card" }, el("div", { class: "toolbar" }, search), holder));
  async function load() {
    const q = new URLSearchParams({ offset: state.users.offset, q: state.users.q });
    const res = await api("GET", "api/users?" + q);
    if (!res.Users.length) { fill(holder, el("div", { class: "empty" }, t("No users"))); return; }
    const rows = [];
    for (const u of res.Users) {
      const status = u.Suspended ? chip(t("Suspended"), "bad") : u.Sessions ? chip(t("Signed in"), "ok") : chip(t("Active"));
      const tr = el("tr", { class: "link" + (state.openUser === u.ID ? " open" : "") },
        el("td", {}, el("div", { class: "name" }, u.Name), u.Email && u.Email !== u.Name ? el("div", { class: "sub" }, u.Email) : null),
        el("td", {}, t("{used} of {max}", { used: size(u.UsedSpace), max: size(u.MaxSpace) }), bar(u.UsedSpace, u.MaxSpace)),
        el("td", { class: "wide" }, u.OrganizationID ? el("a", { href: "#/orgs/" + encodeURIComponent(u.OrganizationID), onclick: (ev) => ev.stopPropagation() }, u.Organization || t("(unnamed)")) : "—",
          u.OrgAdmin ? el("div", { class: "sub" }, t("admin")) : null),
        el("td", { class: "wide" }, date(u.CreateTime)),
        el("td", {}, status));
      tr.addEventListener("click", () => { state.openUser = state.openUser === u.ID ? null : u.ID; run(load); });
      rows.push(tr);
      if (state.openUser === u.ID) rows.push(userDetail(u, load));
    }
    fill(holder, 
      el("table", {},
        el("thead", {}, el("tr", {}, el("th", {}, t("User")), el("th", {}, t("Storage")), el("th", { class: "wide" }, t("Organization")),
          el("th", { class: "wide" }, t("Created")), el("th", {}, t("Status")))),
        el("tbody", {}, rows)),
      pager(res, state.users, load));
  }
  await load();
}

function userDetail(u, reload) {
  const id = encodeURIComponent(u.ID);
  const quota = el("input", { type: "number", min: "0", step: "1", value: String(Math.round(u.MaxSpace / GiB)), "aria-label": t("Quota in GB") });
  quota.style.width = "100px";
  const confirm = el("input", { placeholder: t("Type {name} to confirm", { name: u.Name }), "aria-label": t("Type {name} to confirm", { name: u.Name }) });
  const del = el("button", { type: "button", class: "danger solid" }, t("Delete forever"));
  del.disabled = true;
  confirm.addEventListener("input", () => { del.disabled = confirm.value.trim() !== u.Name; });
  del.addEventListener("click", () => run(async () => {
    await api("DELETE", "api/users/" + id + "?confirm=" + encodeURIComponent(confirm.value.trim()));
    state.openUser = null;
    await reload();
  }));
  return el("tr", { class: "detail" }, el("td", { colspan: "5" }, el("div", { class: "stack" },
    el("dl", { class: "kv" },
      el("dt", {}, t("ID")), el("dd", {}, copyable(u.ID)),
      el("dt", {}, t("Last sign-in")), el("dd", {}, date(u.LastSignIn)),
      el("dt", {}, t("Sessions")), el("dd", {}, String(u.Sessions)),
      u.Suspended ? [el("dt", {}, t("Suspended")), el("dd", {}, date(u.Suspended))] : null,
      el("dt", {}, t("Two-factor")), el("dd", {}, u.SSO ? t("Through the organization's identity provider")
        : [u.Authenticator ? t("Authenticator app") : null, u.SecurityKeys ? t("{n} security keys", { n: u.SecurityKeys }) : null].filter(Boolean).join(", ") || t("None"))),
    el("div", { class: "row" },
      el("form", { class: "row", onsubmit: (ev) => { ev.preventDefault(); run(async () => {
        await api("PUT", "api/users/" + id + "/quota", { MaxSpace: Math.round(Number(quota.value) * GiB) });
        await reload();
      }); } }, quota, el("span", { class: "sub" }, "GB"), el("button", { type: "submit" }, t("Set quota"))),
      u.Suspended
        ? action(t("Unsuspend"), async () => { await api("POST", "api/users/" + id + "/unsuspend"); await reload(); })
        : action(t("Suspend"), async () => { await api("POST", "api/users/" + id + "/suspend"); await reload(); }, "danger"),
      !u.SSO && (u.Authenticator || u.SecurityKeys) ? action(t("Reset two-factor"), () => confirmDialog({
        title: t("Reset two-factor for {name}", { name: u.Name }),
        text: t("For someone who lost their phone or security key. This removes their authenticator app, recovery codes and security keys, and signs them out everywhere. Their password and files are not touched. People posing as a locked-out user are a common attack: check who is asking through a channel you already trust, such as a call back on a known number."),
        button: t("Reset two-factor"),
        reason: true,
        run: async (body) => {
          const r = await api("POST", "api/users/" + id + "/2fa/reset", body);
          await reload();
          return (r.MustSetUp ? t("Two-factor was removed from {name}. Their organization requires it, so their next sign-in can only set up a new one.", { name: u.Name })
            : t("Two-factor was removed from {name}. They can sign in with their password and set up a new one.", { name: u.Name }))
            + " " + (r.Emailed ? t("They were emailed about it.") : t("No email could reach them, so tell them yourself."));
        },
      }), "danger") : null),
    el("div", { class: "row" }, confirm, del))));
}

// ---- Audit log -------------------------------------------------------------

function auditTable(events) {
  if (!events.length) return el("div", { class: "empty" }, t("No events"));
  return el("table", {},
    el("thead", {}, el("tr", {}, el("th", {}, t("When")), el("th", {}, t("Who")), el("th", {}, t("Action")),
      el("th", { class: "wide" }, t("Details")), el("th", { class: "wide" }, t("Address")))),
    el("tbody", {}, events.map((e) => {
      const org = e.TenantID === "operator" ? t("server") : (e.Organization || "");
      return el("tr", {},
        el("td", { class: "sub" }, when(e.Time)),
        el("td", {}, e.ActorID === "operator" ? t("Operator") : (e.Actor || e.ActorID), org ? el("div", { class: "sub" }, org) : null),
        el("td", {}, el("code", {}, e.Action)),
        el("td", { class: "wide sub" }, (e.Target || "").replaceAll(",", ", ")),
        el("td", { class: "wide sub" }, e.ClientIP));
    })));
}

async function auditPage(page) {
  setPage.call(page, "audit", t("Audit log"));
  const search = el("input", { type: "search", placeholder: t("Search by user, organization ID or action"), value: state.audit.q, "aria-label": t("Search by user, organization ID or action") });
  const holder = el("div", {});
  search.addEventListener("input", debounce(() => { state.audit = { offset: 0, q: search.value.trim() }; run(load); }, 250));
  fill(page, el("section", { class: "card" }, el("div", { class: "toolbar" }, search), holder));
  async function load() {
    const q = new URLSearchParams({ offset: state.audit.offset, q: state.audit.q });
    const res = await api("GET", "api/audit?" + q);
    fill(holder, auditTable(res.Events), pager(res, state.audit, load));
  }
  await load();
}

// ---- Email ----------------------------------------------------------------

// The mail outbox (docs/admin.md, "Email"): what the server is sending or
// sent this week, never the text. A failed message can be sent again.
const mailTag = { waiting: ["Waiting", ""], sent: ["Sent", "ok"], failed: ["Failed", "bad"] };
async function mailPage(page) {
  setPage.call(page, "mail", t("Email"));
  const search = el("input", { type: "search", placeholder: t("Search by recipient"), value: state.mail.q, "aria-label": t("Search by recipient") });
  const filter = el("select", { "aria-label": t("All messages") },
    ...[["", "All messages"], ["failed", "Failed"], ["waiting", "Waiting"], ["sent", "Sent"]].map(([v, l]) => {
      const opt = el("option", { value: v }, t(l));
      if (v === state.mail.state) opt.selected = true;
      return opt;
    }));
  const off = el("p", { class: "error banner" }, t("This server has no email set up (SMTP). Messages wait here until it has."));
  off.hidden = true;
  const holder = el("div", {});
  search.addEventListener("input", debounce(() => { state.mail = { offset: 0, q: search.value.trim(), state: state.mail.state }; run(load); }, 250));
  filter.addEventListener("change", () => { state.mail = { offset: 0, q: state.mail.q, state: filter.value }; run(load); });
  fill(page, off, el("section", { class: "card" }, el("div", { class: "toolbar" }, filter, search), holder));
  async function load() {
    const q = new URLSearchParams({ offset: state.mail.offset, q: state.mail.q, state: state.mail.state });
    const res = await api("GET", "api/mail?" + q);
    off.hidden = res.MailConfigured;
    if (!res.Messages.length) { fill(holder, el("div", { class: "empty" }, t("No messages"))); return; }
    fill(holder, el("table", {},
      el("thead", {}, el("tr", {}, el("th", {}, t("When")), el("th", {}, t("To")), el("th", { class: "wide" }, t("What")),
        el("th", {}, t("Status")), el("th", {}, ""))),
      el("tbody", {}, res.Messages.map((m) => {
        const [label, kind] = mailTag[m.State] || [m.State, ""];
        let detail = m.Attempts === 1 ? t("1 try") : t("{n} tries", { n: m.Attempts });
        if (m.State === "waiting" && m.NextTry) detail += ", " + t("next {time}", { time: when(m.NextTry) });
        if (m.State === "sent") detail = t("sent {time}", { time: when(m.FinishTime) });
        const actions = el("div", { class: "row" });
        if (m.CanRetry) actions.append(action(m.State === "failed" ? t("Send again") : t("Send now"), async () => {
          const r = await api("POST", "api/mail/" + m.ID + "/retry");
          await load();
          if (!r.Sent) showError(t("Not sent: {error}. It will be tried again.", { error: r.LastError || "" }));
        }, "small"));
        if (m.State !== "sent") actions.append(action(t("Discard"), async () => { await api("DELETE", "api/mail/" + m.ID); await load(); }, "small danger"));
        return el("tr", {},
          el("td", { class: "sub" }, when(m.CreateTime)),
          el("td", {}, m.To),
          el("td", { class: "wide" }, m.Subject, el("div", { class: "sub" }, m.Kind.replaceAll("_", " "))),
          el("td", {}, chip(t(label), kind), el("div", { class: "sub" }, detail),
            m.LastError && m.State !== "sent" ? el("div", { class: "sub bad" }, m.LastError) : null),
          el("td", {}, actions));
      }))),
    pager(res, state.mail, load));
  }
  await load();
}

// ---- Sign-up --------------------------------------------------------------

async function signupPage(page) {
  setPage.call(page, "signup", t("Sign-up"));
  const res = await api("GET", "api/signup");
  const mode = (value, title, text) => {
    const r = el("input", { type: "radio", name: "mode", value });
    r.checked = res.Mode === value;
    r.addEventListener("change", () => run(async () => { await api("PUT", "api/signup", { Mode: value }); await route(); }));
    return el("label", {}, r, el("b", {}, title), el("span", {}, text));
  };
  const invite = el("input", { placeholder: t("name@example.com or @example.com"), required: true, "aria-label": t("Invitations") });
  invite.style.flex = "1";
  fill(page, el("div", { class: "grid2" },
    card(t("Who can create an account"), null,
      el("div", { class: "modes" },
        mode("open", t("Open"), t("Anyone who can reach the server can create an account.")),
        mode("invite", t("Invite only"), t("Only the addresses and domains below can create an account.")),
        mode("closed", t("Closed"), t("Nobody can sign up. Organization admins can still add users."))),
      res.EmailVerification ? null : el("div", { class: "callout warn" }, el("p", {}, t("Email is not set up on this server, so sign-up cannot check that people own the address they type. With invite only, anyone who knows an invited address could use it.")))),
    el("section", { class: "card" },
      el("div", { class: "head" }, el("h2", {}, t("Invitations"))),
      el("div", { class: "body" }, el("form", { class: "row", onsubmit: (ev) => { ev.preventDefault(); run(async () => {
        await api("POST", "api/signup/invites", { Pattern: invite.value });
        await route();
      }); } }, invite, el("button", { type: "submit", class: "primary" }, t("Invite")))),
      el("ul", { class: "list" }, res.Invites.length ? res.Invites.map((i) => el("li", {},
        el("span", {}, el("span", { class: "name" }, i.Pattern), " ", chip(i.Pattern.startsWith("@") ? t("whole domain") : t("one account"))),
        action(t("Remove"), async () => { await api("DELETE", "api/signup/invites/" + encodeURIComponent(i.Pattern)); await route(); }, "ghost small")))
        : el("li", { class: "muted" }, t("No invitations"))))));
}

// ---- Operators and their API tokens ----------------------------------------

function showOnce(box, title, secret, note) {
  fill(box, el("div", { class: "callout" },
    el("p", {}, title),
    el("code", { class: "secret" }, secret),
    el("p", { class: "sub" }, note),
    el("div", {}, el("button", { class: "small", onclick: () => box.replaceChildren() }, t("Done")))));
}

// shown: a secret to show once on the page as it is drawn again after the change that made it
// ({ box: "code" | "token", title, secret, note }). Shown in the boxes of the new page: the
// ones of the page before are no longer on screen.
async function operatorsPage(page, shown) {
  setPage.call(page, "operators", t("Operators"));
  const me = await api("GET", "api/me");
  const res = await api("GET", "api/operators");
  const codeBox = el("div", {}), tokenBox = el("div", {});
  const reload = (next) => operatorsPage(page, next);
  const status = (o) => o.Status === "active" ? chip(t("Active"), "ok")
    : o.Status === "pending" ? chip(o.SetupExpires ? t("Waiting for setup until {when}", { when: when(o.SetupExpires) }) : t("Waiting for setup"), "warn")
    : chip(t("Disabled"), "bad");
  const rows = res.Operators.map((o) => {
    let acts;
    if (o.ID === me.ID) acts = el("span", { class: "sub" }, t("you"));
    else {
      const act = (label, path, title, text, cls) => action(label, () => confirmDialog({
        title, text, button: label,
        run: async (body) => {
          await api("POST", "api/operators/" + encodeURIComponent(o.ID) + "/" + path, body);
          $("dialog").close();
          await reload();
        },
      }), cls || "ghost small");
      acts = el("div", { class: "row" },
        o.Status === "disabled"
          ? act(t("Enable"), "enable", t("Enable {name}", { name: o.Name }), t("They can sign in again with their password and app."))
          : act(t("Disable"), "disable", t("Disable {name}", { name: o.Name }), t("Disable {name}? They are signed out and their tokens stop working.", { name: o.Name }), "danger small"),
        action(t("Reset password and app"), () => confirmDialog({
          title: t("Reset password and app for {name}", { name: o.Name }),
          text: t("Their password, authenticator app, sessions and tokens stop working, and they get a new setup code. Only do this once you know it is really them asking."),
          button: t("Reset password and app"),
          run: async (body) => {
            const r = await api("POST", "api/operators/" + encodeURIComponent(o.ID) + "/reset", body);
            $("dialog").close();
            await reload({ box: "code", title: t("New setup code for {name}:", { name: o.Name }), secret: r.SetupCode,
              note: t("It works once, until {when}. Their old password, app, sessions and tokens no longer work.", { when: when(r.Expires) }) });
          },
        }), "ghost small"));
    }
    return el("tr", {},
      el("td", {}, o.Name, o.CreatedBy ? el("div", { class: "sub" }, t("added by {name}", { name: o.CreatedBy })) : null),
      el("td", {}, status(o)),
      el("td", { class: "wide sub" }, date(o.Created)),
      el("td", { class: "wide sub" }, o.LastSignIn ? when(o.LastSignIn) : t("never")),
      el("td", {}, acts));
  });
  const newName = el("input", { placeholder: t("name, such as alice"), autocapitalize: "none", spellcheck: "false", required: true, "aria-label": t("Operator name") });
  const addForm = el("form", { class: "row", onsubmit: (ev) => { ev.preventDefault(); if (!newName.reportValidity()) return; run(() => confirmDialog({
    title: t("Add operator"),
    text: t("{name} can then do everything you can here. Their setup code is shown once.", { name: newName.value.trim().toLowerCase() }),
    button: t("Add operator"),
    run: async (body) => {
      const r = await api("POST", "api/operators", { ...body, Name: newName.value });
      $("dialog").close();
      await reload({ box: "code", title: t("Setup code for {name}:", { name: r.Name }), secret: r.SetupCode,
        note: t("Give it to them. It works once, until {when}: they open this panel, choose Set up an account, and add an authenticator app.", { when: when(r.Expires) }) });
    },
  })); } }, newName, el("button", { type: "submit", class: "primary" }, t("Add operator")));

  const tokens = await api("GET", "api/tokens");
  const tokenRows = tokens.Tokens.map((tk) => el("tr", {},
    el("td", {}, tk.Label || t("(no label)"), el("div", { class: "sub" }, tk.ID)),
    el("td", { class: "wide sub" }, date(tk.Created)),
    el("td", { class: "sub" }, date(tk.Expires)),
    el("td", { class: "wide sub" }, tk.LastUsed ? when(tk.LastUsed) : t("never")),
    el("td", {}, action(t("Revoke"), async () => { await api("DELETE", "api/tokens/" + encodeURIComponent(tk.ID)); await reload(); }, "danger small"))));
  const label = el("input", { placeholder: t("label, such as backup script"), "aria-label": t("Label") });
  const days = el("input", { type: "number", min: "1", max: "365", value: "90", title: t("Days"), "aria-label": t("Days") });
  days.style.width = "80px";
  const tokenForm = el("form", { class: "row", onsubmit: (ev) => { ev.preventDefault(); run(() => confirmDialog({
    title: t("Make token"),
    text: t("A token works without signing in until it expires, so keep it like a password."),
    button: t("Make token"),
    run: async (body) => {
      const r = await api("POST", "api/tokens", { ...body, Label: label.value, Days: Number(days.value) || 90 });
      $("dialog").close();
      await reload({ box: "token", title: t("Your new API token:"), secret: r.Token,
        note: t("It is shown once. It works until {date}.", { date: date(r.Expires) }) });
    },
  })); } }, label, days, el("button", { type: "submit", class: "primary" }, t("Make token")));

  const table = (head, body, emptyText) => body.length ? el("table", {}, el("thead", {}, el("tr", {}, head.map(([h, c]) => el("th", c ? { class: c } : {}, h)))), el("tbody", {}, body))
    : el("div", { class: "empty" }, emptyText);
  fill(page, el("div", { class: "stack" },
    card(t("Operators"), null,
      el("p", { class: "muted" }, t("Everyone who runs this server has their own account, with a password and an authenticator app. What each of them does is in the operator log.")),
      table([[t("Operator")], [t("Status")], [t("Created"), "wide"], [t("Last sign-in"), "wide"], [""]], rows, t("No operators")),
      addForm, codeBox),
    card(t("Your API tokens"), null,
      el("p", { class: "muted" }, t("Scripts send a token as Authorization: Bearer … and act as you. A token can use the API, but cannot add operators or make tokens.")),
      table([[t("Token")], [t("Created"), "wide"], [t("Expires")], [t("Last used"), "wide"], [""]], tokenRows, t("No tokens")),
      tokenForm, tokenBox)));
  if (shown) {
    const box = shown.box === "code" ? codeBox : tokenBox;
    showOnce(box, shown.title, shown.secret, shown.note);
    box.scrollIntoView({ block: "nearest" });
  }
}

// ---- Operator log --------------------------------------------------------

async function oplogPage(page) {
  setPage.call(page, "oplog", t("Operator log"));
  const search = el("input", { type: "search", placeholder: t("Search by operator, action or ID"), value: state.oplog.q, "aria-label": t("Search by operator, action or ID") });
  const check = el("div", {}), holder = el("div", {});
  search.addEventListener("input", debounce(() => { state.oplog = { offset: 0, q: search.value.trim() }; run(load); }, 250));
  fill(page, el("section", { class: "card" }, el("div", { class: "toolbar" }, search), el("div", { class: "body" }, check), holder));
  async function load() {
    const q = new URLSearchParams({ offset: state.oplog.offset, q: state.oplog.q });
    const [res, v] = await Promise.all([api("GET", "api/operator-log?" + q), api("GET", "api/operator-log/verify")]);
    fill(check, el("div", { class: "callout " + (v.Intact ? "ok" : "bad") }, el("p", {}, v.Intact
      ? t("Chain intact: {n} entries. Latest hash {hash}… (keep it elsewhere now and then to check later).", { n: v.Entries, hash: v.HeadHash.slice(0, 16) })
      : t("The operator log does not check out: {problem}.", { problem: v.Problem }))));
    const rows = res.Entries.map((e) => el("tr", {},
      el("td", { class: "sub" }, String(e.Seq)),
      el("td", { class: "sub" }, when(e.Time)),
      el("td", {}, e.Operator),
      el("td", {}, el("code", {}, e.Action)),
      el("td", { class: "wide sub" }, (e.Target || "").replaceAll(",", ", ")),
      el("td", { class: "wide sub" }, e.ClientIP)));
    fill(holder, rows.length ? el("table", {},
      el("thead", {}, el("tr", {}, el("th", {}, "#"), el("th", {}, t("When")), el("th", {}, t("Operator")), el("th", {}, t("Action")),
        el("th", { class: "wide" }, t("Details")), el("th", { class: "wide" }, t("Address")))),
      el("tbody", {}, rows)) : el("div", { class: "empty" }, t("No entries")), pager(res, state.oplog, load));
  }
  await load();
}

// ---- Start ----------------------------------------------------------------

applyPrefs();
// Signed in already (a cookie from earlier)?
api("GET", "api/state").then((st) => (st.SignedIn ? start() : showSignin()), () => showSignin());
