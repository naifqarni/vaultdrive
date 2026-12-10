#!/usr/bin/env node
// Teams in Proton's Contacts panel (internal/server/contact_groups.go).
//
//   node web/scripts/teams.mjs <WebClients checkout>
//
// A vaultdrive contact group can be a team: shared with its members in the owner's
// organization, who then see it and can share with all of it. The server does the work; the
// group editor only needs a way to say so. This adds one checkbox, "Share with members as a
// team", to the contact group editor, and sends it as the label's Team field (0 or 1) when the
// group is created or saved. Nothing else in the client changes.
//
// Like the other scripts in this folder, every patch is a plain text replacement that warns
// and is skipped when the upstream code has moved, and it edits tracked files only, so
// `git checkout -- .` undoes it. Run it after minimal.mjs (web/build.sh and
// e2e/scripts/build-client.sh do).
import { existsSync, readFileSync, writeFileSync } from 'node:fs';
import { join } from 'node:path';

const src = process.argv[2];
if (!src || !existsSync(join(src, 'packages'))) {
    console.error('usage: node web/scripts/teams.mjs <WebClients checkout>');
    process.exit(2);
}

let applied = 0;
let warnings = 0;

function patch(file, why, edits) {
    const path = join(src, file);
    if (!existsSync(path)) {
        return;
    }
    let text = readFileSync(path, 'utf8');
    for (const [find, to] of edits) {
        if (text.includes(to)) {
            continue; // already applied
        }
        if (!text.includes(find)) {
            console.warn(`teams: warning: ${file}: ${why}: ${find.slice(0, 80)} not found, skipped`);
            warnings++;
            continue;
        }
        text = text.replace(find, to);
        applied++;
    }
    writeFileSync(path, text);
}

// The group is saved with its Team field.
patch('packages/contacts/hooks/useUpdateGroup.tsx', 'send Team with the group', [
    ['    toCreate: ContactEmail[];\n', '    toCreate: ContactEmail[];\n    team?: boolean;\n'],
    ['async ({ groupID, name, color, toAdd, toRemove, toCreate, onDelayedSave }: UpdateGroupOptions)', 'async ({ groupID, name, color, toAdd, toRemove, toCreate, onDelayedSave, team }: UpdateGroupOptions)'],
    [
        'groupID ? updateLabel(groupID, contactGroupParams) : createContactGroup(contactGroupParams)',
        '((request) => ({ ...request, data: team === undefined ? request.data : { ...request.data, Team: team ? 1 : 0 } }))(groupID ? updateLabel(groupID, contactGroupParams) : createContactGroup(contactGroupParams))',
    ],
]);

// The editor's checkbox.
const modal = 'packages/contacts/group/ContactGroupEditModal.tsx';
patch(modal, 'team checkbox', [
    ["import { Input } from '@proton/atoms/Input/Input';\n", "import { Input } from '@proton/atoms/Input/Input';\nimport Checkbox from '@proton/components/components/input/Checkbox';\n"],
    [
        'useState<{ name: string; color: string; contactEmails: ContactEmail[] }>({',
        'useState<{ name: string; color: string; contactEmails: ContactEmail[]; team: boolean }>({\n        team: !!(contactGroupID && contactGroup && (contactGroup as { Team?: number }).Team),',
    ],
    ['                color: model.color,\n                toAdd,', '                color: model.color,\n                team: model.team,\n                toAdd,'],
    [
        '                <div className="flex flex-nowrap mb-4 flex-column md:flex-row">\n                    <Label htmlFor="contactGroupEmail">',
        `                <Row>
                    <Label htmlFor="contactGroupTeam">{c('Label for contact group team').t\`Team\`}</Label>
                    <Field className="md:flex-1">
                        <Checkbox
                            id="contactGroupTeam"
                            data-testid="create-group:team"
                            checked={model.team}
                            onChange={({ target }: ChangeEvent<HTMLInputElement>) => setModel({ ...model, team: target.checked })}
                        >
                            {c('Label').t\`Share with members as a team\`}
                        </Checkbox>
                        <div className="color-weak text-sm mt-1">
                            {c('Info')
                                .t\`Members from your organization see the team and can share with all of it.\`}
                        </div>
                    </Field>
                </Row>
                <div className="flex flex-nowrap mb-4 flex-column md:flex-row">
                    <Label htmlFor="contactGroupEmail">`,
    ],
]);

console.log(`teams: ${applied} patches applied, ${warnings} warnings`);
if (warnings) {
    process.exitCode = 0; // warnings never break a build
}
