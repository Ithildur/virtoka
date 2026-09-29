import { createContext, useContext } from "react";

import type { Notice } from "../api/maintenance";

export const NoticeReadContext = createContext<{
  notices: Notice[];
  loading: boolean;
  error: string | null;
  reload: () => void;
  isRead: (notice: Notice) => boolean;
  markRead: (notice: Notice) => void;
} | null>(null);

export function useNoticeReader() { return useContext(NoticeReadContext); }
