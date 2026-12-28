import { useEffect, useId, useRef, type RefObject } from 'react';

export function useDialogLightDismiss(ref: RefObject<HTMLDialogElement | null>) {
    useEffect(() => {
        const dialog = ref.current;
        if (!dialog || 'closedBy' in HTMLDialogElement.prototype) return;

        let pressedOutside = false;
        const isOutside = (event: PointerEvent) => {
            const rect = dialog.getBoundingClientRect();
            return (
                event.clientX < rect.left ||
                event.clientX > rect.right ||
                event.clientY < rect.top ||
                event.clientY > rect.bottom
            );
        };

        const onPointerDown = (event: PointerEvent) => {
            pressedOutside = isOutside(event);
        };
        const onPointerUp = (event: PointerEvent) => {
            if (pressedOutside && isOutside(event)) {
                dialog.close();
            }
            pressedOutside = false;
        };

        dialog.addEventListener('pointerdown', onPointerDown);
        dialog.addEventListener('pointerup', onPointerUp);
        return () => {
            dialog.removeEventListener('pointerdown', onPointerDown);
            dialog.removeEventListener('pointerup', onPointerUp);
        };
    }, [ref]);
}

interface ConfirmDialogProps {
    open: boolean;
    title: string;
    description: string;
    confirmLabel: string;
    cancelLabel?: string;
    danger?: boolean;
    onConfirm: () => void;
    onCancel: () => void;
}

export function ConfirmDialog({
    open,
    title,
    description,
    confirmLabel,
    cancelLabel = 'Cancel',
    danger = true,
    onConfirm,
    onCancel,
}: ConfirmDialogProps) {
    const dialogRef = useRef<HTMLDialogElement>(null);
    const cancelRef = useRef<HTMLButtonElement>(null);
    const titleId = useId();
    const descriptionId = useId();

    useDialogLightDismiss(dialogRef);

    useEffect(() => {
        const dialog = dialogRef.current;
        if (!dialog) return;

        if (open && !dialog.open) {
            dialog.returnValue = '';
            dialog.showModal();
            cancelRef.current?.focus();
        } else if (!open && dialog.open) {
            dialog.close();
        }
    }, [open]);

    return (
        <dialog
            ref={dialogRef}
            className="confirm-dialog"
            aria-labelledby={titleId}
            aria-describedby={descriptionId}
            {...({ closedby: 'any' } as Record<string, unknown>)}
            onClose={(event) => {
                const accepted = event.currentTarget.returnValue === 'confirm';
                event.currentTarget.returnValue = '';
                if (accepted) {
                    onConfirm();
                } else {
                    onCancel();
                }
            }}
        >
            <div className="confirm-dialog-body">
                <h1 id={titleId}>{title}</h1>
                <p id={descriptionId}>{description}</p>
                <form method="dialog" className="confirm-dialog-actions">
                    <button ref={cancelRef} type="submit" value="cancel" className="btn">
                        {cancelLabel}
                    </button>
                    <button type="submit" value="confirm" className={danger ? 'btn btn-danger' : 'btn btn-primary'}>
                        {confirmLabel}
                    </button>
                </form>
            </div>
        </dialog>
    );
}
