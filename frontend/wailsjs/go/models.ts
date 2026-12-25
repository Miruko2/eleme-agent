export namespace main {
	
	export class SavedAddress {
	    address_id: string;
	    title: string;
	    alias?: string;
	    tag?: string;
	    saved_at: string;
	
	    static createFrom(source: any = {}) {
	        return new SavedAddress(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.address_id = source["address_id"];
	        this.title = source["title"];
	        this.alias = source["alias"];
	        this.tag = source["tag"];
	        this.saved_at = source["saved_at"];
	    }
	}
	export class AddressChoice {
	    saved?: SavedAddress;
	    applied: boolean;
	    notice: string;
	
	    static createFrom(source: any = {}) {
	        return new AddressChoice(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.saved = this.convertValues(source["saved"], SavedAddress);
	        this.applied = source["applied"];
	        this.notice = source["notice"];
	    }
	
		convertValues(a: any, classs: any, asMap: boolean = false): any {
		    if (!a) {
		        return a;
		    }
		    if (a.slice && a.map) {
		        return (a as any[]).map(elem => this.convertValues(elem, classs));
		    } else if ("object" === typeof a) {
		        if (asMap) {
		            for (const key of Object.keys(a)) {
		                a[key] = new classs(a[key]);
		            }
		            return a;
		        }
		        return new classs(a);
		    }
		    return a;
		}
	}
	export class AddressOption {
	    address_id: string;
	    index: number;
	    title: string;
	    tag?: string;
	    recipient_masked?: string;
	    phone_masked?: string;
	    detail: string;
	    is_saved_default: boolean;
	
	    static createFrom(source: any = {}) {
	        return new AddressOption(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.address_id = source["address_id"];
	        this.index = source["index"];
	        this.title = source["title"];
	        this.tag = source["tag"];
	        this.recipient_masked = source["recipient_masked"];
	        this.phone_masked = source["phone_masked"];
	        this.detail = source["detail"];
	        this.is_saved_default = source["is_saved_default"];
	    }
	}
	export class AddressList {
	    addresses: AddressOption[];
	    saved_default?: SavedAddress;
	    saved_default_available: boolean;
	    notice?: string;
	
	    static createFrom(source: any = {}) {
	        return new AddressList(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.addresses = this.convertValues(source["addresses"], AddressOption);
	        this.saved_default = this.convertValues(source["saved_default"], SavedAddress);
	        this.saved_default_available = source["saved_default_available"];
	        this.notice = source["notice"];
	    }
	
		convertValues(a: any, classs: any, asMap: boolean = false): any {
		    if (!a) {
		        return a;
		    }
		    if (a.slice && a.map) {
		        return (a as any[]).map(elem => this.convertValues(elem, classs));
		    } else if ("object" === typeof a) {
		        if (asMap) {
		            for (const key of Object.keys(a)) {
		                a[key] = new classs(a[key]);
		            }
		            return a;
		        }
		        return new classs(a);
		    }
		    return a;
		}
	}
	
	export class MonitoringState {
	    active: boolean;
	    interval: number;
	    note: string;
	
	    static createFrom(source: any = {}) {
	        return new MonitoringState(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.active = source["active"];
	        this.interval = source["interval"];
	        this.note = source["note"];
	    }
	}
	export class OrderProgress {
	    status_key: string;
	    status_label: string;
	    raw_status: string;
	    stage: number;
	    stage_label: string;
	    rider?: string;
	    eta?: string;
	    distance?: string;
	    distance_m?: number;
	    order_ref?: string;
	    highlights: string[];
	
	    static createFrom(source: any = {}) {
	        return new OrderProgress(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.status_key = source["status_key"];
	        this.status_label = source["status_label"];
	        this.raw_status = source["raw_status"];
	        this.stage = source["stage"];
	        this.stage_label = source["stage_label"];
	        this.rider = source["rider"];
	        this.eta = source["eta"];
	        this.distance = source["distance"];
	        this.distance_m = source["distance_m"];
	        this.order_ref = source["order_ref"];
	        this.highlights = source["highlights"];
	    }
	}
	
	export class Tracker {
	    url: string;
	    title: string;
	    page_kind: string;
	    page_label: string;
	    logged_in: boolean;
	    login_required: boolean;
	    order?: OrderProgress;
	    notice?: string;
	    page_text?: string;
	    updated_at: string;
	    page_loaded_at?: string;
	    stale?: boolean;
	    fingerprint: string;
	    error?: string;
	    pay_ready?: boolean;
	    alert_problem?: string;
	    saved_address?: SavedAddress;
	    order_note?: string;
	
	    static createFrom(source: any = {}) {
	        return new Tracker(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.url = source["url"];
	        this.title = source["title"];
	        this.page_kind = source["page_kind"];
	        this.page_label = source["page_label"];
	        this.logged_in = source["logged_in"];
	        this.login_required = source["login_required"];
	        this.order = this.convertValues(source["order"], OrderProgress);
	        this.notice = source["notice"];
	        this.page_text = source["page_text"];
	        this.updated_at = source["updated_at"];
	        this.page_loaded_at = source["page_loaded_at"];
	        this.stale = source["stale"];
	        this.fingerprint = source["fingerprint"];
	        this.error = source["error"];
	        this.pay_ready = source["pay_ready"];
	        this.alert_problem = source["alert_problem"];
	        this.saved_address = this.convertValues(source["saved_address"], SavedAddress);
	        this.order_note = source["order_note"];
	    }
	
		convertValues(a: any, classs: any, asMap: boolean = false): any {
		    if (!a) {
		        return a;
		    }
		    if (a.slice && a.map) {
		        return (a as any[]).map(elem => this.convertValues(elem, classs));
		    } else if ("object" === typeof a) {
		        if (asMap) {
		            for (const key of Object.keys(a)) {
		                a[key] = new classs(a[key]);
		            }
		            return a;
		        }
		        return new classs(a);
		    }
		    return a;
		}
	}
	export class UpdateStatus {
	    state: string;
	    current_version: string;
	    latest_version?: string;
	    release_url?: string;
	    notes?: string;
	    available: boolean;
	    can_auto_apply: boolean;
	    progress?: number;
	    downloaded?: number;
	    total?: number;
	    error?: string;
	    manual?: boolean;
	
	    static createFrom(source: any = {}) {
	        return new UpdateStatus(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.state = source["state"];
	        this.current_version = source["current_version"];
	        this.latest_version = source["latest_version"];
	        this.release_url = source["release_url"];
	        this.notes = source["notes"];
	        this.available = source["available"];
	        this.can_auto_apply = source["can_auto_apply"];
	        this.progress = source["progress"];
	        this.downloaded = source["downloaded"];
	        this.total = source["total"];
	        this.error = source["error"];
	        this.manual = source["manual"];
	    }
	}

}

