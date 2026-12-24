import { copyText } from "@eondeed/ui";
import { useQuery } from "@tanstack/react-query";
import { Copy } from "lucide-react";
import { QRCodeSVG } from "qrcode.react";
import { AddressBlock, Modal, Notice } from "../kit";
import { useOverlay } from "../overlay";
import { useActive, useWallet } from "../store";

export function ReceiveModal({ onClose }: { onClose: () => void }) {
  const me = useActive();
  const { t, toast } = useWallet();
  const { openModal } = useOverlay();
  const acct = useQuery({ queryKey: ["account", me.address], queryFn: () => t.call("account.get", { account: me.address }) });
  return (
    <Modal
      title="接收"
      onClose={onClose}
      footer={
        <button type="button" className="btn btn-primary" data-autofocus onClick={onClose}>
          完成
        </button>
      }
    >
      <div className="grid gap-5 sm:grid-cols-[auto_1fr] sm:items-center">
        {/* 二维码固定白底黑码，深色主题下也一样，这样别的设备才扫得出来。 */}
        <div className="w-fit rounded-control bg-white p-3">
          <QRCodeSVG value={me.address} size={168} level="M" bgColor="#ffffff" fgColor="#0b0d12" />
        </div>
        <div className="min-w-0">
          <p className="text-sm text-fg-2">账户 {me.name} 的地址</p>
          <AddressBlock address={me.address} className="mt-1.5" />
          <button type="button" className="btn btn-sm mt-3" onClick={() => void copyText(me.address).then(() => toast("ok", "地址已复制。"), () => toast("bad", "复制失败，请到“账户”页里复制。"))}>
            <Copy size={14} />
            复制地址
          </button>
        </div>
      </div>
      <div className="mt-5 grid gap-3">
        <Notice>把地址发给对方。对方转 RWC 或者把仓单转让给你，都用这一个地址。地址有 96 位，请用“复制地址”，不要手抄。</Notice>
        {acct.data && !acct.data.registered && (
          <Notice tone="warn">
            这个账户还没有登记公钥。收 RWC 不受影响，但接收仓单之前必须先登记。
            <button type="button" className="link ml-1" onClick={() => openModal({ kind: "register" })}>
              现在登记
            </button>
          </Notice>
        )}
      </div>
    </Modal>
  );
}
