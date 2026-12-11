export type WorkbenchSaveAction = () => Promise<boolean>;
export type WorkbenchSaveRegistration = (save: WorkbenchSaveAction | null) => void;
export type WorkbenchLeaveAction = () => boolean | void;
export type WorkbenchLeaveRequest = (action: WorkbenchLeaveAction, dirty?: boolean) => void;
