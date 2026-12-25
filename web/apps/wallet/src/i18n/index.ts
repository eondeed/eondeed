import { messages, type Dict } from "@eondeed/sdk";
import { useMessages } from "@eondeed/ui";
import { en } from "./en";
import { zh, type Messages } from "./zh";

const dict: Dict<Messages> = { zh, en };

/** 钱包界面的文字，跟着当前语言走。 */
export function useM(): Messages {
  return useMessages(dict);
}

/** 组件之外取文字用。 */
export function currentMessages(): Messages {
  return messages(dict);
}
