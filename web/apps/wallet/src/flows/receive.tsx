import { copyText } from "@eondeed/ui";
import { useQuery } from "@tanstack/react-query";
import { Copy } from "lucide-react";
import { QRCodeSVG } from "qrcode.react";
import { useM } from "../i18n";
import { AddressBlock, Modal, Notice } from "../kit";
import { useOverlay } from "../overlay";
import { useActive, useWallet } from "../store";

export function ReceiveModal({ onClose }: { onClose: () => void }) {
  const m = useM();
  const me = useActive();
  const { t, toast } = useWallet();
  const { openModal } = useOverlay();
  const acct = useQuery({ queryKey: ["account", me.address], queryFn: () => t.call("account.get", { account: me.address }) });
  return (
    <Modal
      title={m.receive.title}
      onClose={onClose}
      footer={
        <button type="button" className="btn btn-primary" data-autofocus onClick={onClose}>
          {m.common.done}
        </button>
      }
    >
      <div className="grid gap-5 sm:grid-cols-[auto_1fr] sm:items-center">
        {/* 二维码固定白底黑码，深色主题下也一样，这样别的设备才扫得出来。 */}
        <div className="w-fit rounded-control bg-white p-3">
          <QRCodeSVG value={me.address} size={168} level="M" bgColor="#ffffff" fgColor="#132337" />
        </div>
        <div className="min-w-0">
          <p className="text-sm text-fg-2">{m.receive.of(me.name)}</p>
          <AddressBlock address={me.address} className="mt-1.5" />
          <button type="button" className="btn btn-sm mt-3" onClick={() => void copyText(me.address).then(() => toast("ok", m.receive.copied), () => toast("bad", m.receive.copyFailed))}>
            <Copy size={14} />
            {m.common.copyAddress}
          </button>
        </div>
      </div>
      {acct.data && !acct.data.registered && (
        <div className="mt-5">
          <Notice tone="warn">
            {m.receive.needRegister}
            <button type="button" className="link ml-1.5" onClick={() => openModal({ kind: "register" })}>
              {m.common.registerNow}
            </button>
          </Notice>
        </div>
      )}
    </Modal>
  );
}
