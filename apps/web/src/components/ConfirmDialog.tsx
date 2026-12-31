// Lucian UX/UI Prompt #436 · MIT License (c) 2026 Seokwoooo · https://lucianlabs.dev/uxui-prompt/#436
'use client';

import { useEffect, useId, useRef } from 'react';
import { UserX } from 'lucide-react';

interface Props {
  title: string;
  message: string;
  confirmLabel: string;
  onConfirm: () => void;
  /** Called once the dialog is closed, whichever way that happened. */
  onClose: () => void;
}

export function ConfirmDialog({ title, message, confirmLabel, onConfirm, onClose }: Props) {
  const ref = useRef<HTMLDialogElement>(null);
  const id = useId();

  // A native modal dialog brings the focus trap, Esc and giving the focus back.
  useEffect(() => {
    const dialog = ref.current!;
    if (!dialog.open) dialog.showModal();
  }, []);

  return (
    <dialog ref={ref} role="alertdialog" aria-labelledby={`${id}t`} aria-describedby={`${id}p`} className="u436" onClose={onClose}>
      <div className="u436-ic" aria-hidden="true">
        <UserX className="h-7 w-7" />
      </div>
      <h3 id={`${id}t`}>{title}</h3>
      <p id={`${id}p`}>{message}</p>
      <div className="u436-bs">
        <button type="button" className="u436-no" onClick={() => ref.current?.close()}>
          Cancel
        </button>
        <button
          type="button"
          className="u436-ok"
          onClick={() => {
            onConfirm();
            ref.current?.close();
          }}
        >
          {confirmLabel}
        </button>
      </div>
    </dialog>
  );
}
