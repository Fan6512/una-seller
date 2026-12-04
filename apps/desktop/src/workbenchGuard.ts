export type WorkbenchSaveAction = () => Promise<boolean>;
export type WorkbenchSaveRegistration = (save: WorkbenchSaveAction | null) => void;
export type WorkbenchLeaveRequest = (action: () => void, dirty?: boolean) => void;
