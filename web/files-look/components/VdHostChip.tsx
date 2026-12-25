// vaultdrive: Drive's host chip (Ledger, decision 6): the server's host, then the upload state
// read from Drive's own upload queue (@proton/drive/modules/upload): "Uploading 2 files · 64%"
// while files of this browser are being encrypted and uploaded, "All synced" once none is
// waiting or in progress and none failed. Nothing else is read; nothing is sent.
import { c, msgid } from 'ttag';
import { useShallow } from 'zustand/react/shallow';

import { LedgerHostChip } from '@proton/components/components/ledger/LedgerHostChip';
import { UploadStatus, useUploadQueueStore } from '@proton/drive/modules/upload';

const ACTIVE = new Set<string>([
    UploadStatus.Pending,
    UploadStatus.Preparing,
    UploadStatus.Waiting,
    UploadStatus.InProgress,
    UploadStatus.ConflictFound,
    UploadStatus.PausedServer,
]);

export const useVdUploadState = () =>
    useUploadQueueStore(
        useShallow((state) => {
            let count = 0;
            let failed = 0;
            let done = 0;
            let total = 0;
            for (const item of state.getQueue() as any[]) {
                if (item.status === UploadStatus.Failed) {
                    failed++;
                }
                if (!ACTIVE.has(item.status)) {
                    continue;
                }
                count++;
                total += Number(item.clearTextExpectedSize) || 0;
                done += Number(item.uploadedBytes) || 0;
            }
            const percent = total > 0 ? Math.min(99, Math.floor((done * 100) / total)) : 0;
            return { count, failed, percent };
        })
    );

export const VdUploadStatus = () => {
    const { count, failed, percent } = useVdUploadState();
    if (count > 0) {
        return (
            <>
                <span className="vd-host-chip-ring" style={{ '--p': percent } as any} aria-hidden="true" />
                <span>
                    {c('vd:Ledger').ngettext(msgid`Uploading ${count} file`, `Uploading ${count} files`, count)}
                    {` · ${percent}%`}
                </span>
            </>
        );
    }
    if (failed > 0) {
        return null;
    }
    return (
        <>
            <span className="vd-host-chip-ok" aria-hidden="true" />
            <span>{c('vd:Ledger').t`All synced`}</span>
        </>
    );
};

export const VdHostChip = ({ className }: { className?: string }) => (
    <LedgerHostChip className={className} status={<VdUploadStatus />} />
);
