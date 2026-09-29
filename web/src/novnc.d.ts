declare module "@novnc/novnc" {
  type RFBCredentials = {
    password?: string;
    target?: string;
    username?: string;
  };

  export default class RFB extends EventTarget {
    focusOnClick: boolean;
    resizeSession: boolean;
    scaleViewport: boolean;
    viewOnly: boolean;

    constructor(
      target: HTMLElement,
      url: string,
      options?: { credentials?: RFBCredentials; shared?: boolean; wsProtocols?: string[] },
    );

    disconnect(): void;
    sendCredentials(credentials: RFBCredentials): void;
  }
}
