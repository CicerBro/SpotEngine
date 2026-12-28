import { Check, Copy } from 'lucide-react';
import { useEffect, useRef, useState } from 'react';

interface CopyButtonProps {
    value: string;
    label?: string;
    ariaLabel?: string;
    className?: string;
}

let lastAnnouncement = '';

export function CopyButton({ value, label = 'Copy', ariaLabel, className = 'btn' }: CopyButtonProps) {
    const [status, setStatus] = useState<'idle' | 'copied' | 'failed'>('idle');
    const [announcement, setAnnouncement] = useState('');
    const timer = useRef<number | undefined>(undefined);

    useEffect(() => {
        return () => window.clearTimeout(timer.current);
    }, []);

    function announce(ok: boolean) {
        window.clearTimeout(timer.current);
        let message = ok ? 'Copied' : 'Copy failed';
        if (message === lastAnnouncement) {
            message += '\u00A0';
        }
        lastAnnouncement = message;

        setStatus(ok ? 'copied' : 'failed');
        setAnnouncement('');
        window.requestAnimationFrame(() => setAnnouncement(message));

        timer.current = window.setTimeout(() => {
            setStatus('idle');
            setAnnouncement('');
        }, 2000);
    }

    async function handleCopy() {
        if (!value) return;
        try {
            await navigator.clipboard.writeText(value);
            announce(true);
        } catch {
            announce(false);
        }
    }

    return (
        <span className="copy-control">
            <button
                type="button"
                className={className}
                aria-label={ariaLabel}
                data-copied={status === 'copied' ? '' : undefined}
                data-failed={status === 'failed' ? '' : undefined}
                onClick={handleCopy}
            >
                {status === 'copied' ? <Check size={15} aria-hidden="true" /> : <Copy size={15} aria-hidden="true" />}
                {label}
            </button>
            <span className="copy-status" role="status" data-failed={status === 'failed' ? 'true' : undefined}>
                {announcement}
            </span>
        </span>
    );
}
