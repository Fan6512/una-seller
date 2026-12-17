<!-- Public-repository reference copy: fenced examples removed; original export retained outside Git. -->

---
title: 默认模块
language_tabs:
  - shell: Shell
  - http: HTTP
  - javascript: JavaScript
  - ruby: Ruby
  - python: Python
  - php: PHP
  - java: Java
  - go: Go
toc_footers: []
includes: []
search: true
code_clipboard: true
highlight_theme: darkula
headingLevel: 2
generator: "@tarslib/widdershins v4.0.30"

---

# 默认模块

Base URLs:

# Authentication

# 开放接口/商家端/基础接口

<a id="opId2026072301"></a>

## POST 获取物流公司列表

POST /customer/common/fetch/get_logistics_list

> Body 请求参数

[示例已省略，参见原始导出]

### 请求参数

|名称|位置|类型|必选|说明|
|---|---|---|---|---|
|AppKey|header|string| 是 |none|
|Signature|header|string| 是 |none|
|RequestTimestamp|header|string| 是 |none|
|x-apifox-debug|header|boolean| 否 |none|
|body|body|object| 是 |none|

> 返回示例

> 200 Response

[示例已省略，参见原始导出]

### 返回结果

|状态码|状态码含义|说明|数据模型|
|---|---|---|---|
|200|[OK](https://tools.ietf.org/html/rfc7231#section-6.3.1)|none|Inline|

### 返回数据结构

状态码 **200**

|名称|类型|必选|约束|中文名|说明|
|---|---|---|---|---|---|
|» result|string|true|none||none|
|» code|string|true|none||none|
|» message|string|true|none||none|
|» data|object|true|none||none|
|»» logisticsList|[object]|true|none||none|
|»»» logisticsId|string|true|none||物流ID|
|»»» logisticName|string|true|none||物流名称|
|» requestLogId|integer|true|none||none|

<a id="opId20260725001"></a>

## POST 获取平台和站点信息映射

POST /customer/common/fetch/get_platform_and_site_info_list_map

### 请求参数

|名称|位置|类型|必选|说明|
|---|---|---|---|---|
|AppKey|header|string| 是 |none|
|Signature|header|string| 是 |none|
|RequestTimestamp|header|string| 是 |none|
|x-apifox-debug|header|boolean| 否 |none|

> 返回示例

> 200 Response

[示例已省略，参见原始导出]

### 返回结果

|状态码|状态码含义|说明|数据模型|
|---|---|---|---|
|200|[OK](https://tools.ietf.org/html/rfc7231#section-6.3.1)|none|Inline|

### 返回数据结构

状态码 **200**

|名称|类型|必选|约束|中文名|说明|
|---|---|---|---|---|---|
|» result|string|true|none||none|
|» code|string|true|none||none|
|» message|string|true|none||none|
|» data|object|true|none||none|
|»» platformAndSiteInfoListMap|object|true|none||none|
|»»» tiktok|[object]|true|none|平台|none|
|»»»» site|string|true|none|地址|none|
|»»»» name|string|true|none|名称|none|
|»»»» currencyCode|string|true|none|支持的币种|none|
|» env|string|true|none||none|
|» version|integer|true|none||none|
|» requestLogId|integer|true|none||none|

# 开放接口/商家端/仓库

<a id="opId20260721001"></a>

## POST 获取仓库列表

POST /customer/warehouse/fetch/get_warehouse_list

获取仓库的地址信息、联系人信息

> Body 请求参数

[示例已省略，参见原始导出]

### 请求参数

|名称|位置|类型|必选|说明|
|---|---|---|---|---|
|AppKey|header|string| 是 |none|
|Signature|header|string| 是 |none|
|RequestTimestamp|header|string| 是 |none|
|x-apifox-debug|header|boolean| 否 |none|
|body|body|object| 是 |none|
|» page|body|string| 是 |none|
|» pageSize|body|string| 是 |none|

> 返回示例

> 200 Response

[示例已省略，参见原始导出]

### 返回结果

|状态码|状态码含义|说明|数据模型|
|---|---|---|---|
|200|[OK](https://tools.ietf.org/html/rfc7231#section-6.3.1)|none|Inline|

### 返回数据结构

状态码 **200**

|名称|类型|必选|约束|中文名|说明|
|---|---|---|---|---|---|
|» result|string|true|none||none|
|» code|string|true|none||none|
|» message|string|true|none||none|
|» data|object|true|none||none|
|»» list|[object]|true|none||none|
|»»» warehouseId|string|true|none||仓库ID|
|»»» warehouseName|string|true|none||仓库名称|
|»»» contactName|string|true|none||联系人|
|»»» contactMobile|string|true|none||联系人电话|
|»»» countryName|string|true|none||国家|
|»»» countryAreaCode|string|true|none||国家简码|
|»»» provinceName|string|true|none||省|
|»»» provinceAreaCode|string|true|none||省份编码|
|»»» cityName|string|true|none||市|
|»»» cityAreaCode|string|true|none||市编码|
|»»» countyName|string|true|none||县|
|»»» countyAreaCode|string|true|none||县编码|
|»»» townName|string¦null|true|none||城镇|
|»»» townAreaCode|string¦null|true|none||城镇编码|
|»»» fullAddress|string|true|none||none|
|» requestLogId|integer|true|none||none|

<a id="opId20260721003"></a>

## POST 获取首公里预报仓库

POST /customer/warehouse/fetch/get_shopee_first_mile_transit_warehouse_list

获取首公里预报的仓库信息，shopee认证货代支持获取认证货代的仓库

> Body 请求参数

[示例已省略，参见原始导出]

### 请求参数

|名称|位置|类型|必选|说明|
|---|---|---|---|---|
|AppKey|header|string| 是 |none|
|Signature|header|string| 是 |none|
|RequestTimestamp|header|string| 是 |none|
|x-apifox-debug|header|boolean| 否 |none|
|body|body|object| 是 |none|

> 返回示例

> 200 Response

[示例已省略，参见原始导出]

### 返回结果

|状态码|状态码含义|说明|数据模型|
|---|---|---|---|
|200|[OK](https://tools.ietf.org/html/rfc7231#section-6.3.1)|none|Inline|

### 返回数据结构

状态码 **200**

|名称|类型|必选|约束|中文名|说明|
|---|---|---|---|---|---|
|» result|string|true|none||none|
|» code|string|true|none||none|
|» message|string|true|none||none|
|» data|object|true|none||none|
|»» transitWarehouseList|[object]|true|none||none|
|»»» warehouseId|string|true|none||仓库ID|
|»»» warehouseNameCn|string|true|none||仓库中文名称|
|»»» warehouseNameEn|string|true|none||仓库英文名称|
|»»» warehouseType|integer|true|none||类型：0-平台仓库, 1-货代仓库|
|» requestLogId|integer|true|none||none|

# 开放接口/商家端/用户

<a id="opId202607210004"></a>

## POST 获取用户信息

POST /customer/customer/fetch/get_customer_info

获取当前账号的账户余额、账户id信息；

> Body 请求参数

[示例已省略，参见原始导出]

### 请求参数

|名称|位置|类型|必选|说明|
|---|---|---|---|---|
|AppKey|header|string| 是 |none|
|Signature|header|string| 是 |none|
|RequestTimestamp|header|string| 是 |none|
|x-apifox-debug|header|boolean| 否 |none|
|body|body|object| 是 |none|

> 返回示例

> 200 Response

[示例已省略，参见原始导出]

### 返回结果

|状态码|状态码含义|说明|数据模型|
|---|---|---|---|
|200|[OK](https://tools.ietf.org/html/rfc7231#section-6.3.1)|none|Inline|

### 返回数据结构

状态码 **200**

|名称|类型|必选|约束|中文名|说明|
|---|---|---|---|---|---|
|» result|string|true|none||none|
|» code|string|true|none||none|
|» message|string|true|none||none|
|» data|object|true|none||none|
|»» customer|object|true|none||none|
|»»» customerId|string|true|none|客户ID|none|
|»»» customerName|string|true|none|名称|none|
|»»» balance|string|true|none|账号余额|none|
|» requestLogId|integer|true|none||none|

# 开放接口/商家端/货品

<a id="opId20260727001"></a>

## POST 货品列表

POST /customer/goods/fetch/search_goods_list

> Body 请求参数

[示例已省略，参见原始导出]

### 请求参数

|名称|位置|类型|必选|中文名|说明|
|---|---|---|---|---|---|
|AppKey|header|string| 是 ||none|
|Signature|header|string| 是 ||none|
|RequestTimestamp|header|string| 是 ||none|
|x-apifox-debug|header|boolean| 否 ||none|
|body|body|object| 是 ||none|
|» goodsClass|body|string| 否 | 货品类型|商品(1)，赠品(2)，耗材(3)|
|» goodsSkuOuterId|body|string| 否 | 货品SKU编码|none|
|» goodsSkuOuterIds|body|[string]| 否 | 批量查询货品SKU编码|none|
|» startGmtCreate|body|string| 否 | 创建时间（起）|none|
|» endGmtCreate|body|string| 否 | 创建时间（止）|none|
|» page|body|string| 是 ||none|
|» pageSize|body|string| 是 ||none|

> 返回示例

> 200 Response

[示例已省略，参见原始导出]

### 返回结果

|状态码|状态码含义|说明|数据模型|
|---|---|---|---|
|200|[OK](https://tools.ietf.org/html/rfc7231#section-6.3.1)|none|Inline|

### 返回数据结构

状态码 **200**

|名称|类型|必选|约束|中文名|说明|
|---|---|---|---|---|---|
|» result|string|true|none||none|
|» code|string|true|none||none|
|» message|string|true|none||none|
|» data|object|true|none||none|
|»» goodsList|[object]|true|none||none|
|»»» goodsId|string|false|none|商品ID|none|
|»»» customerId|string|false|none|客户ID|none|
|»»» accountId|string|false|none|货代ID|none|
|»»» isSingleSku|string|false|none|是否单规格|0否，1是|
|»»» goodsClass|string|false|none|货品类型|1-商品，2-赠品，3-耗材|
|»»» goodsName|string|false|none|货品名称|none|
|»»» logoUrl|string|false|none|货品图片链接|none|
|»»» skuList|[object]|false|none|SKU列表|none|
|»»»» goodsSkuId|string|true|none|SKUID|none|
|»»»» goodsSkuOuterId|string|true|none|货品SKU|none|
|»»»» goodsSkuSubName|string|true|none|货品规格|none|
|»»»» logoUrl|string|true|none|SKU图片链接|none|
|»»»» isSingleSku|string|true|none||none|
|»»»» goodsAttributeList|[object]|true|none||none|
|»»»»» attributeName|string|true|none||规格名称|
|»»»»» attributeValue|string|true|none||规格值|
|»»» gmtCreate|string|false|none|创建时间|none|
|»»» gmtModified|string|false|none|编辑时间|none|
|»» total|integer|true|none|总条数|none|
|»» page|integer|true|none|页|none|
|»» pageSize|integer|true|none||none|
|» requestLogId|integer|true|none||none|

<a id="opId20260727002"></a>

## POST 添加单规格货品

POST /customer/goods/operate/save_single_sku_goods

修改货品时：货品SKU不允许修改

> Body 请求参数

[示例已省略，参见原始导出]

### 请求参数

|名称|位置|类型|必选|中文名|说明|
|---|---|---|---|---|---|
|AppKey|header|string| 是 ||none|
|Signature|header|string| 是 ||none|
|RequestTimestamp|header|string| 否 ||none|
|x-apifox-debug|header|boolean| 否 ||none|
|body|body|object| 是 ||none|
|» goodsClass|body|integer| 是 | 货品类型|1-商品，2-赠品，3-耗材|
|» goodsSkuOuterId|body|string| 是 | 货品SKU|none|
|» goodsName|body|string| 是 | 货品名称|none|
|» goodsSkuSubName|body|string| 是 | 货品规格|none|
|» logoUrl|body|string| 是 | 货品图片|none|
|» goodsId|body|string| 否 | 商品ID|修改货品需要传|
|» goodsSkuId|body|string| 否 | SKU ID|修改货品需要传|

> 返回示例

> 200 Response

[示例已省略，参见原始导出]

### 返回结果

|状态码|状态码含义|说明|数据模型|
|---|---|---|---|
|200|[OK](https://tools.ietf.org/html/rfc7231#section-6.3.1)|none|Inline|

### 返回数据结构

状态码 **200**

|名称|类型|必选|约束|中文名|说明|
|---|---|---|---|---|---|
|» result|string|true|none||none|
|» code|string|true|none||none|
|» message|string|true|none||none|
|» data|object|true|none||none|
|»» goodsId|string|true|none|货品ID|none|
|»» goodsSkuId|string|true|none|货品SKU ID|none|
|»» goodsDetail|object|true|none|货品需求|none|
|»»» goodsId|string|true|none|货品ID|none|
|»»» customerId|string|true|none|客户ID|none|
|»»» accountId|string|true|none|货代ID|none|
|»»» isSingleSku|string|true|none|是否单规格|0否，1是|
|»»» goodsClass|string|true|none|货品类型|1-商品，2-赠品，3-耗材|
|»»» goodsName|string|true|none|货品名称|none|
|»»» gmtCreate|string|true|none||none|
|»»» gmtModified|string|true|none||none|
|»»» goodsSkuList|[object]|true|none||none|
|»»»» goodsSkuId|string|false|none|货品SKU ID|none|
|»»»» goodsSkuOuterId|string|false|none|货品SKU|none|
|»»»» goodsSkuSubName|string|false|none|货品规格|none|
|»»»» logoUrl|string|false|none||none|
|» requestLogId|integer|true|none||none|

<a id="opId20260727003"></a>

## POST 添加多规格货品

POST /customer/goods/operate/save_multi_sku_goods

> Body 请求参数

[示例已省略，参见原始导出]

### 请求参数

|名称|位置|类型|必选|中文名|说明|
|---|---|---|---|---|---|
|AppKey|header|string| 是 ||none|
|Signature|header|string| 是 ||none|
|RequestTimestamp|header|string| 是 ||none|
|x-apifox-debug|header|boolean| 否 ||none|
|body|body|object| 是 ||none|
|» goodsClass|body|string| 是 | 货品类型|1-商品，2-赠品，3-耗材|
|» goodsName|body|string| 是 | 货品名称|none|
|» goodsSkuList|body|[object]| 是 | 货品SKU列表|none|
|»» goodsSkuOuterId|body|string| 是 | 货品SKU|none|
|»» logoUrl|body|string| 否 | 货品SKU图片链接|none|
|»» goodsAttributeList|body|[object]| 是 | 货品规格|none|
|»»» attributeName|body|string| 是 | 规格名称|none|
|»»» attributeValue|body|string| 是 | 规格值|none|

> 返回示例

> 200 Response

[示例已省略，参见原始导出]

### 返回结果

|状态码|状态码含义|说明|数据模型|
|---|---|---|---|
|200|[OK](https://tools.ietf.org/html/rfc7231#section-6.3.1)|none|Inline|

### 返回数据结构

状态码 **200**

|名称|类型|必选|约束|中文名|说明|
|---|---|---|---|---|---|
|» result|string|true|none||none|
|» code|string|true|none||none|
|» message|string|true|none||none|
|» data|object|true|none||none|
|»» goodsId|string|true|none|货品ID|none|
|»» goodsSkuIds|[string]|true|none|货品SKU IDS|none|
|»» goodsDetail|object|true|none|详情|none|
|»»» goodsId|string|true|none|货品ID|none|
|»»» customerId|string|true|none|客户ID|none|
|»»» accountId|string|true|none|货代ID|none|
|»»» isSingleSku|string|true|none|是否单规格|0否，1是|
|»»» goodsClass|string|true|none|货品类型|1-商品，2-赠品，3-耗材|
|»»» goodsName|string|true|none|货品名称|none|
|»»» gmtCreate|string|true|none||none|
|»»» gmtModified|string|true|none||none|
|»»» goodsSkuList|[object]|true|none|货品SKU列表|none|
|»»»» goodsSkuId|string|false|none|货品SKUID|none|
|»»»» goodsSkuOuterId|string|false|none|货品SKU|none|
|»»»» goodsSkuSubName|string|false|none|规格名称|none|
|»»»» logoUrl|string|false|none|货品图片链接|none|
|»»»» goodsAttributeList|[object]|false|none|规格属性|none|
|»»»»» attributeName|null|true|none|规格名称|none|
|»»»»» attributeValue|null|true|none|规格值|none|
|» openapiReqId|integer|true|none||none|

# 开放接口/商家端/订单

<a id="opId20260728001"></a>

## POST 获取增值服务

POST /customer/pack_added_service/fetch/get_pack_added_service_list

获取仓库提供的增值服务内容及费用，获取后，可以在提交代打包的时候添加增值服务；

> Body 请求参数

[示例已省略，参见原始导出]

### 请求参数

|名称|位置|类型|必选|中文名|说明|
|---|---|---|---|---|---|
|AppKey|header|string| 是 ||none|
|Signature|header|string| 是 ||none|
|RequestTimestamp|header|string| 是 ||none|
|x-apifox-debug|header|boolean| 否 ||none|
|body|body|object| 是 ||none|

> 返回示例

> 200 Response

[示例已省略，参见原始导出]

### 返回结果

|状态码|状态码含义|说明|数据模型|
|---|---|---|---|
|200|[OK](https://tools.ietf.org/html/rfc7231#section-6.3.1)|none|Inline|

### 返回数据结构

状态码 **200**

|名称|类型|必选|约束|中文名|说明|
|---|---|---|---|---|---|
|» result|string|true|none||none|
|» code|string|true|none||none|
|» message|string|true|none||none|
|» data|object|true|none||none|
|»» packAddedServiceList|[object]|true|none|普通服务|none|
|»»» packAddedServiceId|string|true|none|增值服务ID|none|
|»»» serviceName|string|true|none|增值服务名称|none|
|»»» serviceFee|string|true|none|增值服务费用|none|
|»»» status|string|true|none|状态|enable-启用，disable-禁用|
|»» alibbPackAddedServiceList|[object]|true|none|1688官方服务|none|
|»»» packAddedServiceId|string|false|none|增值服务ID|none|
|»»» serviceName|string|false|none|增值服务名称|none|
|»»» serviceFee|string|false|none|增值服务费用|none|
|»»» status|string|false|none|状态|enable-启用，disable-禁用|
|» requestLogId|integer|true|none||none|

<a id="opId20260721005"></a>

## POST 获取订单

POST /customer/order/fetch/search_order_page

获取订单信息

> Body 请求参数

[示例已省略，参见原始导出]

### 请求参数

|名称|位置|类型|必选|中文名|说明|
|---|---|---|---|---|---|
|AppKey|header|string| 是 ||none|
|Signature|header|string| 是 ||none|
|RequestTimestamp|header|string| 是 ||none|
|x-apifox-debug|header|boolean| 否 ||none|
|body|body|object| 是 ||none|
|» tab|body|string| 是 | 货小易订单状态|wait_submit-待提交打包，part_submit-部分提交打包，wait_process-已提交待处理，has_process-已处理，has_problem-问题件，has_closed-已隔离|
|» platform|body|string| 否 | 平台|none|
|» platformOrderSn|body|string| 否 | 订单编号|none|
|» isCb|body|string| 否 | 订单类型|0,：本土，1：跨境|
|» gmtCreateFrom|body|string| 否 | 创建时间起始|none|
|» gmtCreateTo|body|string| 否 | 创建时间结束|none|
|» page|body|string| 是 | 页面|none|
|» pageSize|body|string| 是 | 条数|none|

### 返回结果

|状态码|状态码含义|说明|数据模型|
|---|---|---|---|
|200|[OK](https://tools.ietf.org/html/rfc7231#section-6.3.1)|none|None|

<a id="opId20260721006"></a>

## POST 申请运单号

POST /customer/order/operate/batch_apply_package_tracking_no

申请尾程运单号

> Body 请求参数

[示例已省略，参见原始导出]

### 请求参数

|名称|位置|类型|必选|中文名|说明|
|---|---|---|---|---|---|
|AppKey|header|string| 是 ||none|
|Signature|header|string| 是 ||none|
|RequestTimestamp|header|string| 是 ||none|
|x-apifox-debug|header|boolean| 否 ||none|
|body|body|object| 是 ||none|
|» platformOrderPackageIds|body|[integer]| 是 | 订单包裹ID|none|

> 返回示例

> 200 Response

[示例已省略，参见原始导出]

### 返回结果

|状态码|状态码含义|说明|数据模型|
|---|---|---|---|
|200|[OK](https://tools.ietf.org/html/rfc7231#section-6.3.1)|none|Inline|

### 返回数据结构

状态码 **200**

|名称|类型|必选|约束|中文名|说明|
|---|---|---|---|---|---|
|» platformOrderPackageIAndLogisticsNoMap|object|true|none|包裹ID和运单号的映射|none|
|»» SF20260724|string|true|none|快递单号|none|
|» errors|[object]|false|none|申请运单号失败的包裹信息|none|
|»» platformOrderPackageId|string|false|none|订单包裹ID|none|
|»» platformOrderSn|string|false|none|订单号|none|
|»» platformPackageId|string|false|none||none|
|»» appPackageNo|string|false|none||none|
|»» platformOrderId|string|false|none||none|
|»» errorMsg|string|false|none|错误信息|none|
|»» errorCode|string|false|none|错误编码|none|

<a id="opId20260721007"></a>

## POST 首公里预报

POST /customer/order/operate/bind_shopee_first_mile

shopee订单发起首公里预报

> Body 请求参数

[示例已省略，参见原始导出]

### 请求参数

|名称|位置|类型|必选|中文名|说明|
|---|---|---|---|---|---|
|AppKey|header|string| 是 ||none|
|Signature|header|string| 是 ||none|
|RequestTimestamp|header|string| 是 ||none|
|x-apifox-debug|header|boolean| 否 ||none|
|body|body|object| 是 ||none|
|» fmTn|body|string| 是 | 预报单号|none|
|» logisticsId|body|string| 是 | 物流ID|通过接口/customer/common/get_logistics_list获取|
|» shopeeWarehouseId|body|string| 是 | shopee仓库ID|通过/customer/warehouse/get_shopee_first_mile_transit_warehouse_list获取|
|» shopeeWarehouseType|body|string| 是 | shopee仓库类型|none|
|» platformOrderPackageId|body|string| 是 | 平台订单ID|none|

> 返回示例

> 200 Response

[示例已省略，参见原始导出]

### 返回结果

|状态码|状态码含义|说明|数据模型|
|---|---|---|---|
|200|[OK](https://tools.ietf.org/html/rfc7231#section-6.3.1)|none|Inline|

### 返回数据结构

状态码 **200**

|名称|类型|必选|约束|中文名|说明|
|---|---|---|---|---|---|
|» result|string|true|none||none|
|» code|string|true|none||none|
|» message|string|true|none||none|
|» requestLogId|integer|true|none||none|

<a id="opId20260721008"></a>

## POST 提交代打包

POST /customer/order/operate/submit_platform_order_package

提交平台销售订单的代打包信息，提交后，仓库就可以收到代打包订单。

> Body 请求参数

[示例已省略，参见原始导出]

### 请求参数

|名称|位置|类型|必选|中文名|说明|
|---|---|---|---|---|---|
|AppKey|header|string| 是 ||none|
|Signature|header|string| 是 ||none|
|RequestTimestamp|header|string| 否 ||none|
|x-apifox-debug|header|boolean| 否 ||none|
|body|body|object| 是 ||none|
|» warehouseId|body|string| 是 | 仓库ID|none|
|» platformOrderId|body|string| 是 | 平台订单ID|none|
|» customerNote|body|string| 否 | 客户备注|none|
|» isSubmitAlibbServiceOrder|body|integer| 是 | 是否选择1688官方服务|服务方式：0否，1是|
|» packages|body|[object]| 是 | 提交代打包的包裹列表|none|
|»» platformOrderPackageId|body|string| 是 | 订单包裹ID|none|
|»» packAddedServiceIds|body|[integer]| 否 | 订单包裹打包增值服务ID|none|
|»» items|body|[object]| 是 | 代打包的包裹商品列表|none|
|»»» platformOrderItemId|body|string| 是 | 订单商品ID|none|
|»»» headPackages|body|[object]| 否 | 国内包裹列表|出货方式选择“国内快递包裹”必填|
|»»»» trackingNo|body|string| 否 | 国内快递单号|none|
|»»»» logisticsCompany|body|string| 否 | 物流公司|none|
|»»» purchaseOrderList|body|[object]| 否 | 采购订单|出货方式选择“采购订单”必填|
|»»»» purchasePlatform|body|string| 否 | 采购平台|taobao-淘宝 ，tmall-天猫，jd-京东，1688-1688，yangkeduo-拼多多|
|»»»» purchaseOrderSn|body|string| 否 | 采购单号|none|
|»»»» purchaseOrderBuyer|body|string| 否 | 采购账号|none|
|»»» goodsSkuList|body|[object]| 否 | 货品SKU列表|出货方式选择“使用库存”必填|
|»»»» goodsSkuOuterId|body|string| 是 ||商品SKU信息|
|»»»» quantity|body|integer| 是 ||数量|
|»» giftList|body|[object]| 否 | 赠品列表|none|
|»»» quantity|body|integer| 否 ||数量|
|»»» goodsSkuOuterId|body|string| 否 ||赠品SKU|
|»» packagingMaterialList|body|[object]| 否 | 耗材列表|none|
|»»» quantity|body|integer| 否 ||耗材数量|
|»»» goodsSkuOuterId|body|string| 否 ||耗材SKU|
|» logisticsId|body|string| 否 | 首公里预报物流公司ID|none|
|» fmTn|body|string| 否 | 首公里预报单号|none|
|» shopeeWarehouseId|body|string| 否 | shopee仓库ID|none|
|» shopeeWarehouseType|body|string| 否 | shopee仓库类型|none|

> 返回示例

> 200 Response

[示例已省略，参见原始导出]

### 返回结果

|状态码|状态码含义|说明|数据模型|
|---|---|---|---|
|200|[OK](https://tools.ietf.org/html/rfc7231#section-6.3.1)|none|Inline|

### 返回数据结构

状态码 **200**

|名称|类型|必选|约束|中文名|说明|
|---|---|---|---|---|---|
|» result|string|true|none||none|
|» code|string|true|none||none|
|» message|string|true|none||none|
|» openapiReqId|integer|true|none||none|

<a id="opId20260721009"></a>

## POST 修改订单

POST /customer/order/operate/update_package_info

支持修改已提交未打包的订单的代打包信息。（已经提交到货代的订单）

> Body 请求参数

[示例已省略，参见原始导出]

### 请求参数

|名称|位置|类型|必选|中文名|说明|
|---|---|---|---|---|---|
|AppKey|header|string| 是 ||none|
|Signature|header|string| 是 ||none|
|RequestTimestamp|header|string| 是 ||none|
|x-apifox-debug|header|boolean| 否 ||none|
|body|body|object| 是 ||none|
|» orderId|body|string| 是 | 订单ID|none|
|» warehouseId|body|string| 是 | 仓库ID|none|
|» items|body|[object]| 是 | 商品包裹信息|none|
|»» orderItemId|body|string| 否 | 订单商品ID|none|
|»» headPackages|body|[object]| 否 | 国内包裹列表|headPackages、purchaseOrderList、goodsSkuList不能全为空|
|»»» trackingNo|body|string| 是 | 国内快递单号|none|
|»»» logisticsCompany|body|string| 是 | 物流公司|none|
|»» purchaseOrderList|body|[object]| 否 | 采购订单列表|none|
|»»» purchasePlatform|body|string| 是 | 采购平台|none|
|»»» purchaseOrderSn|body|string| 是 | 采购单号|none|
|»»» purchaseOrderBuyer|body|string| 是 | 采购账号|none|
|»» goodsSkuList|body|[object]| 否 | 货品SKU列表|none|
|»»» goodsSkuOuterId|body|string| 是 | 货品SKU编码|none|
|»»» quantity|body|string| 是 | 货品数量|none|
|» giftList|body|[object]| 否 | 赠品列表|none|
|»» goodsSkuOuterId|body|string| 是 | 赠品SKU|none|
|»» quantity|body|string| 是 | 赠品数量|none|
|» packagingMaterialList|body|[object]| 否 | 耗材列表|none|
|»» goodsSkuOuterId|body|string| 是 | 赠品SKU|none|
|»» quantity|body|string| 是 | 赠品数量|none|
|» customerNote|body|string| 否 | 客户备注|none|
|» isSendSystemNotice|body|string| 否 | 是否发送通知|0否，1是（默认1）|
|» packAddedServiceIds|body|[string]| 否 | 增值服务ID|none|

> 返回示例

> 200 Response

[示例已省略，参见原始导出]

### 返回结果

|状态码|状态码含义|说明|数据模型|
|---|---|---|---|
|200|[OK](https://tools.ietf.org/html/rfc7231#section-6.3.1)|none|Inline|

### 返回数据结构

状态码 **200**

|名称|类型|必选|约束|中文名|说明|
|---|---|---|---|---|---|
|» result|string|true|none||none|
|» code|string|true|none||none|
|» message|string|true|none||none|
|» data|object|true|none||none|
|» requestLogId|integer|true|none||none|

<a id="opId20260721010"></a>

## POST 添加备注

POST /customer/order/operate/add_order_chat_msg

支持针对订单添加商家备注，提供给仓库做打包辅助。（已经提交到货代的订单）

> Body 请求参数

[示例已省略，参见原始导出]

### 请求参数

|名称|位置|类型|必选|中文名|说明|
|---|---|---|---|---|---|
|AppKey|header|string| 是 ||none|
|Signature|header|string| 是 ||none|
|RequestTimestamp|header|string| 是 ||none|
|x-apifox-debug|header|boolean| 否 ||none|
|body|body|object| 是 ||none|
|» orderId|body|string| 否 | 订单ID|none|
|» platformOrderId|body|string| 否 | 平台订单ID|还未提交到货代的订单ID|
|» content|body|string| 是 ||none|

> 返回示例

> 200 Response

[示例已省略，参见原始导出]

### 返回结果

|状态码|状态码含义|说明|数据模型|
|---|---|---|---|
|200|[OK](https://tools.ietf.org/html/rfc7231#section-6.3.1)|none|Inline|

### 返回数据结构

状态码 **200**

|名称|类型|必选|约束|中文名|说明|
|---|---|---|---|---|---|
|» result|string|true|none||none|
|» code|string|true|none||none|
|» message|string|true|none||none|
|» data|object|true|none||none|
|» requestLogId|integer|true|none||none|

<a id="opId20260721011"></a>

## POST 问题件恢复

POST /customer/order/operate/reset_has_problem

支持将问题件恢复处理（已经提交到货代的订单）

> Body 请求参数

[示例已省略，参见原始导出]

### 请求参数

|名称|位置|类型|必选|中文名|说明|
|---|---|---|---|---|---|
|AppKey|header|string| 是 ||none|
|Signature|header|string| 是 ||none|
|RequestTimestamp|header|string| 是 ||none|
|x-apifox-debug|header|boolean| 否 ||none|
|body|body|object| 是 ||none|
|» orderIds|body|[string]| 是 ||订单ID|

> 返回示例

> 200 Response

[示例已省略，参见原始导出]

### 返回结果

|状态码|状态码含义|说明|数据模型|
|---|---|---|---|
|200|[OK](https://tools.ietf.org/html/rfc7231#section-6.3.1)|none|Inline|

### 返回数据结构

状态码 **200**

|名称|类型|必选|约束|中文名|说明|
|---|---|---|---|---|---|
|» result|string|true|none||none|
|» code|string|true|none||none|
|» message|string|true|none||none|
|» data|object|true|none||none|
|»» orderIdAndRetMap|object|true|none||none|
|»»» 202607251151520565|object|true|none|订单ID|none|
|»»»» result|string|true|none|状态|成功：success，失败：fail|
|» requestLogId|integer|true|none||none|

<a id="opId20260721012"></a>

## POST 隔离订单

POST /customer/order/operate/close_order

支持隔离订单（已经提交到货代的订单）

> Body 请求参数

[示例已省略，参见原始导出]

### 请求参数

|名称|位置|类型|必选|中文名|说明|
|---|---|---|---|---|---|
|AppKey|header|string| 是 ||none|
|Signature|header|string| 是 ||none|
|RequestTimestamp|header|string| 是 ||none|
|x-apifox-debug|header|boolean| 否 ||none|
|body|body|object| 是 ||none|
|» orderIds|body|[string]| 是 ||none|

> 返回示例

> 200 Response

[示例已省略，参见原始导出]

### 返回结果

|状态码|状态码含义|说明|数据模型|
|---|---|---|---|
|200|[OK](https://tools.ietf.org/html/rfc7231#section-6.3.1)|none|Inline|

### 返回数据结构

状态码 **200**

|名称|类型|必选|约束|中文名|说明|
|---|---|---|---|---|---|
|» result|string|true|none||none|
|» code|string|true|none||none|
|» message|string|true|none||none|
|» data|object|true|none||none|
|»» orderIdAndRetMap|object|true|none||none|
|»»» 202607251151520565|object|true|none|订单ID|none|
|»»»» result|string|true|none||none|
|» requestLogId|integer|true|none|状态|成功：success，失败：fail|

<a id="opId20260721013"></a>

## POST 取消隔离

POST /customer/order/operate/restore_closed

支持将隔离订单取消隔离（已经提交到货代的订单）

> Body 请求参数

[示例已省略，参见原始导出]

### 请求参数

|名称|位置|类型|必选|中文名|说明|
|---|---|---|---|---|---|
|AppKey|header|string| 是 ||none|
|Signature|header|string| 是 ||none|
|RequestTimestamp|header|string| 是 ||none|
|x-apifox-debug|header|boolean| 否 ||none|
|body|body|object| 是 ||none|
|» orderIds|body|[string]| 是 | 订单ID|none|

> 返回示例

> 200 Response

[示例已省略，参见原始导出]

### 返回结果

|状态码|状态码含义|说明|数据模型|
|---|---|---|---|
|200|[OK](https://tools.ietf.org/html/rfc7231#section-6.3.1)|none|Inline|

### 返回数据结构

状态码 **200**

|名称|类型|必选|约束|中文名|说明|
|---|---|---|---|---|---|
|» result|string|true|none||none|
|» code|string|true|none||none|
|» message|string|true|none||none|
|» data|object|true|none||none|
|»» restoreCloseOrderErrorList|[string]|true|none|取消隔离失败列表|none|
|» requestLogId|integer|true|none||none|

# 开放接口/商家端/财务

<a id="opId20260721013"></a>

## POST 消费明细

POST /customer/finance/fetch/consume_detail_list

查询与仓库产生的所有的消费明细信息。只支持查询时间间隔90天的消费明细

> Body 请求参数

[示例已省略，参见原始导出]

### 请求参数

|名称|位置|类型|必选|中文名|说明|
|---|---|---|---|---|---|
|AppKey|header|string| 是 ||none|
|Signature|header|string| 是 ||none|
|RequestTimestamp|header|string| 是 ||none|
|x-apifox-debug|header|boolean| 否 ||none|
|body|body|object| 是 ||none|
|» gmtCreateStart|body|string| 是 | 开始时间|none|
|» gmtCreateEnd|body|string| 是 | 结束时间|none|
|» page|body|string| 是 | 页码|none|
|» pageSize|body|string| 是 | 条数|none|

> 返回示例

> 200 Response

[示例已省略，参见原始导出]

### 返回结果

|状态码|状态码含义|说明|数据模型|
|---|---|---|---|
|200|[OK](https://tools.ietf.org/html/rfc7231#section-6.3.1)|none|Inline|

### 返回数据结构

状态码 **200**

|名称|类型|必选|约束|中文名|说明|
|---|---|---|---|---|---|
|» result|string|true|none||none|
|» code|string|true|none||none|
|» message|string|true|none||none|
|» data|object|true|none||none|
|»» consumeDetailList|[object]|true|none||none|
|»»» accountId|string|false|none|货代ID|none|
|»»» customerId|string|false|none|客户ID|none|
|»»» type|string|false|none|费用类型|goods_sku_warehouse_storage_bill-仓储费，goods_return_apply-申请退仓，return-退货，order_return_package_charge-退件，pack_added-增值扣费，pack-打包，manual_deduction-手动扣款，<br />warehouse_stock_order_added_service-备货单增值服务，warehouse_stock_order_deduction-备货单扣款，order_logistics_cost-物流扣费|
|»»» tabText|string|false|none|费用类型名称|none|
|»»» amount|string|false|none|消费金额|none|
|»»» beforeBalance|string|false|none||none|
|»»» afterBalance|string|false|none|余额|none|
|»»» note|string|false|none|备注|none|
|»»» warehouseId|null|false|none|仓库ID|none|
|»»» warehouseName|null|false|none|仓库名称|none|
|»»» gmtCreate|string|false|none|创建时间|none|
|»» total|string|true|none||none|
|»» page|integer|true|none||none|
|»» pageSize|integer|true|none||none|
|» requestLogId|integer|true|none||none|

# 开放接口/商家端/库存

<a id="opId20260721014"></a>

## POST 查询货品库存

POST /customer/goods_sku_warehouse/fetch/search_goods_sku_warehouse_list

查询所有备货在仓库的商品的事实库存数据

> Body 请求参数

[示例已省略，参见原始导出]

### 请求参数

|名称|位置|类型|必选|中文名|说明|
|---|---|---|---|---|---|
|AppKey|header|string| 是 ||none|
|Signature|header|string| 是 ||none|
|RequestTimestamp|header|string| 是 ||none|
|x-apifox-debug|header|boolean| 否 ||none|
|body|body|object| 是 ||none|
|» warehouseId|body|string| 否 | 仓库ID|none|
|» goodsSkuOuterId|body|string| 否 | 货品SKU|none|
|» page|body|string| 是 | 页|none|
|» pageSize|body|string| 是 | 每页条数|none|

> 返回示例

> 200 Response

[示例已省略，参见原始导出]

### 返回结果

|状态码|状态码含义|说明|数据模型|
|---|---|---|---|
|200|[OK](https://tools.ietf.org/html/rfc7231#section-6.3.1)|none|Inline|

### 返回数据结构

状态码 **200**

|名称|类型|必选|约束|中文名|说明|
|---|---|---|---|---|---|
|» result|string|true|none||none|
|» code|string|true|none||none|
|» message|string|true|none||none|
|» data|object|true|none||none|
|»» goodsSkuWarehouseList|[object]|true|none|货品库存列表|none|
|»»» goodsSkuWarehouseId|string|false|none|货品库存ID|none|
|»»» customerId|string|false|none|客户ID|none|
|»»» accountId|string|false|none|货代ID|none|
|»»» warehouseId|string|false|none|仓库ID|none|
|»»» stockNum|string|false|none|库存总量|none|
|»»» availableStockNum|string|false|none|可用库存|none|
|»»» lockedStockNum|string|false|none|预占库存|none|
|»»» onWayNum|string|false|none|在途库存|none|
|»»» goodsSkuId|string|false|none|货品SKU ID|none|
|»»» goodsId|string|false|none|货品ID|none|
|»»» goodsClass|string|false|none|货品类型|1-商品，2-赠品，3-耗材|
|»»» goodsSkuSubName|string|false|none|规格|none|
|»»» goodsSkuOuterId|string|false|none|货品SKU|none|
|»»» gmtModified|string|false|none|修改时间|none|
|»»» gmtCreate|string|false|none|创建时间|none|
|»» total|integer|true|none||none|
|»» page|integer|true|none||none|
|»» pageSize|integer|true|none||none|
|» requestLogId|integer|true|none||none|

<a id="opId20260721016"></a>

## POST 查询出入库记录

POST /customer/goods_sku_warehouse/fetch/search_goods_sku_warehouse_log_list

查询备货在仓库的货品的出入库流水信息

> Body 请求参数

[示例已省略，参见原始导出]

### 请求参数

|名称|位置|类型|必选|中文名|说明|
|---|---|---|---|---|---|
|AppKey|header|string| 是 ||none|
|Signature|header|string| 是 ||none|
|RequestTimestamp|header|string| 是 ||none|
|x-apifox-debug|header|boolean| 否 ||none|
|body|body|object| 是 ||none|
|» warehouseId|body|string| 是 ||none|
|» bizCode|body|string| 是 ||none|
|» goodsSkuOuterId|body|string| 是 ||none|
|» bizNo|body|string| 是 ||none|
|» gmtCreateStart|body|string| 是 ||none|
|» gmtCreateEnd|body|string| 是 ||none|
|» page|body|integer| 是 ||none|
|» pageSize|body|integer| 是 ||none|

> 返回示例

> 200 Response

[示例已省略，参见原始导出]

### 返回结果

|状态码|状态码含义|说明|数据模型|
|---|---|---|---|
|200|[OK](https://tools.ietf.org/html/rfc7231#section-6.3.1)|none|Inline|

### 返回数据结构

状态码 **200**

|名称|类型|必选|约束|中文名|说明|
|---|---|---|---|---|---|
|» result|string|true|none||none|
|» code|string|true|none||none|
|» message|string|true|none||none|
|» data|object|true|none||none|
|»» goodsSkuWarehouseLogList|[object]|true|none||none|
|»»» goodsSkuWarehouseId|string|false|none|关联库ID|none|
|»»» customerId|string|false|none|客户ID|none|
|»»» accountId|string|false|none|货代ID|none|
|»»» warehouseId|string|false|none|仓库ID|none|
|»»» goodsId|string|false|none|货品ID|none|
|»»» goodsSkuId|string|false|none|货品SKU ID|none|
|»»» goodsSkuOuterId|string|false|none|货品SKU|none|
|»»» goodsSkuSubName|string|false|none|货品规格|none|
|»»» goodsClass|string|false|none|货品类型|1-商品，2-赠品，3-耗材|
|»»» goodsClassName|string|false|none|货品类型文本|none|
|»»» bizCode|string|false|none|关联业务类型Code|warehouse_stock_order_in_storage-备货入库，<br />order_out_storage-销售出库<br />out_by_change_cell-更换货架位下架<br />in_by_change_cell-更换货架位上架，<br />return_out_storage-退仓出库<br />return_package_in_storage-退货入库<br />manual_in_storage-手动入库<br />allocate_in_storage-调拨入库<br />other_in_storage-其他入库<br />open_in_storage-开放接口入库<br />manual_return_out_storage-手动退仓出库<br />allocate_out_storage-调拨出库<br />other_out_storage-其他出库<br />open_out_storage-开放接口出库<br />shelf_cell_clear-货架清空<br />take_stock_out_storage-仓库盘点<br />take_stock_in_storage-仓库盘点|
|»»» bizName|string|false|none|关联业务类型文本|none|
|»»» bizRelatedId|string|false|none|关联业务类型ID|none|
|»»» beforeStockNum|string|false|none|变更前库存|none|
|»»» afterStockNum|string|false|none|变跟后库存|none|
|»»» changeStockNum|string|false|none|变更数量|none|
|»»» gmtCreate|string|false|none|创建时间|none|
|»»» gmtModified|string|false|none|更新时间|none|
|»» total|string|true|none||none|
|»» page|integer|true|none||none|
|»» pageSize|integer|true|none||none|
|» requestLogId|integer|true|none||none|

# 开放接口/商家端/备货单

<a id="opId202607270003"></a>

## POST 获取指定仓库下可用的增值服务列表

POST /customer/warehouse_stock_order/fetch/get_customer_enable_warehouse_added_service_list

> Body 请求参数

[示例已省略，参见原始导出]

### 请求参数

|名称|位置|类型|必选|中文名|说明|
|---|---|---|---|---|---|
|AppKey|header|string| 是 ||none|
|Signature|header|string| 是 ||none|
|RequestTimestamp|header|string| 是 ||none|
|x-apifox-debug|header|boolean| 否 ||none|
|body|body|object| 是 ||none|
|» warehouseId|body|integer| 是 ||none|

> 返回示例

> 200 Response

[示例已省略，参见原始导出]

### 返回结果

|状态码|状态码含义|说明|数据模型|
|---|---|---|---|
|200|[OK](https://tools.ietf.org/html/rfc7231#section-6.3.1)|none|Inline|

### 返回数据结构

状态码 **200**

|名称|类型|必选|约束|中文名|说明|
|---|---|---|---|---|---|
|» result|string|true|none||none|
|» code|string|true|none||none|
|» message|string|true|none||none|
|» data|object|true|none||none|
|»» serviceList|[object]|true|none|增值服务列表|none|
|»»» warehouseAddedServiceId|string|false|none|增值服务ID|none|
|»»» warehouseId|string|false|none|仓库ID|none|
|»»» serviceName|string|false|none|服务名称|none|
|»»» serviceFee|string|false|none|服务费用|none|
|»»» serviceUnit|string|false|none|单位|stock_order-每个订单，sku-每个SKU|
|»»» status|string|false|none|状态|enable-启用，disable-禁用|
|»»» gmtCreate|string|false|none||none|
|»»» gmtModified|string|false|none||none|
|» requestLogId|integer|true|none||none|

<a id="opId20260721015"></a>

## POST 创建备货单

POST /customer/warehouse_stock_order/operate/save

创建需要备货在仓库的货品

> Body 请求参数

[示例已省略，参见原始导出]

### 请求参数

|名称|位置|类型|必选|中文名|说明|
|---|---|---|---|---|---|
|AppKey|header|string| 是 ||none|
|Signature|header|string| 是 ||none|
|RequestTimestamp|header|string| 是 ||none|
|x-apifox-debug|header|boolean| 否 ||none|
|body|body|object| 是 ||none|
|» warehouseId|body|string| 是 | 仓库ID|none|
|» trackingNo|body|string| 是 | 物流单号|none|
|» warehouseAddedServiceIds|body|[string]| 是 | 增值服务|“获取指定仓库下可用的增值服务列表”接口获取|
|» shippingFee|body|string| 是 | 头程运费|none|
|» otherFee|body|string| 是 | 其它费用|none|
|» customerNote|body|string| 是 | 备注|none|
|» goodsList|body|[object]| 是 | 备货的货品列表|none|
|»» goodsSkuOuterId|body|string| 是 | 货品SKU|none|
|»» quantity|body|string| 是 | 货品数量|none|
|»» boxNum|body|string| 否 | 打包箱数|none|
|»» purchasePrice|body|string| 否 | 采购单价|none|
|» isDraft|body|string| 是 | 是否草稿|0否，1是。未提交仓库前都可保存至草稿箱|

> 返回示例

> 200 Response

[示例已省略，参见原始导出]

### 返回结果

|状态码|状态码含义|说明|数据模型|
|---|---|---|---|
|200|[OK](https://tools.ietf.org/html/rfc7231#section-6.3.1)|none|Inline|

### 返回数据结构

状态码 **200**

|名称|类型|必选|约束|中文名|说明|
|---|---|---|---|---|---|
|» result|string|true|none||none|
|» code|string|true|none||none|
|» message|string|true|none||none|
|» data|object|true|none||none|
|»» warehouseStockOrderId|string|true|none||none|
|» openapiReqId|integer|true|none||none|

<a id="opId202607270005"></a>

## POST 备货单列表

POST /customer/warehouse_stock_order/fetch/search_list

> Body 请求参数

[示例已省略，参见原始导出]

### 请求参数

|名称|位置|类型|必选|中文名|说明|
|---|---|---|---|---|---|
|AppKey|header|string| 是 ||none|
|Signature|header|string| 是 ||none|
|RequestTimestamp|header|string| 是 ||none|
|x-apifox-debug|header|boolean| 否 ||none|
|body|body|object| 是 ||none|
|» trackingNo|body|string| 否 ||none|
|» warehouseId|body|string| 否 ||none|
|» warehouseStockOrderId|body|string| 否 ||none|
|» gmtCreateStart|body|string| 否 ||none|
|» gmtCreateEnd|body|string| 否 ||none|
|» page|body|integer| 是 ||none|
|» pageSize|body|integer| 是 ||none|

> 返回示例

> 200 Response

[示例已省略，参见原始导出]

### 返回结果

|状态码|状态码含义|说明|数据模型|
|---|---|---|---|
|200|[OK](https://tools.ietf.org/html/rfc7231#section-6.3.1)|none|Inline|

### 返回数据结构

状态码 **200**

|名称|类型|必选|约束|中文名|说明|
|---|---|---|---|---|---|
|» result|string|true|none||none|
|» code|string|true|none||none|
|» message|string|true|none||none|
|» data|object|true|none||none|
|»» orderList|[object]|true|none||none|
|»»» warehouseStockOrderId|string|false|none|备货单号|none|
|»»» customerId|string|false|none|客户ID|none|
|»»» accountId|string|false|none|货代ID|none|
|»»» warehouseId|string|false|none|仓库ID|none|
|»»» trackingNo|string|false|none|物流单号|none|
|»»» shippingFee|string|false|none|头程运费|none|
|»»» otherFee|string|false|none|其他费用|none|
|»»» warehouseAddedServiceFee|string|false|none|增值费用|none|
|»»» customerNote|string|false|none|客户备注|none|
|»»» accountNote|null|false|none|货代备注|none|
|»»» qcSn|string|false|none||none|
|»»» status|string|false|none|状态|draft-草稿，wait_sign-待签收，wait_check-待查验，wait_qc-待质检，wait_in_storage-待入库，finish-完成入库，discard-废弃|
|»»» gmtSign|null|false|none|签收时间|none|
|»»» gmtCheck|null|false|none|查验时间|none|
|»»» gmtInStorageStart|null|false|none|上架开始时间|none|
|»»» gmtInStorageEnd|null|false|none|上架结束时间|none|
|»»» gmtFinish|null|false|none|完成时间|none|
|»»» gmtDiscard|null|false|none|废弃时间|none|
|»»» gmtCreate|string|false|none|创建时间|none|
|»»» gmtModified|string|false|none|修改时间|none|
|»»» goodsList|[object]|false|none|货品列表|none|
|»»»» warehouseStockOrderGoodsId|string|false|none||none|
|»»»» goodsId|string|false|none|货品ID|none|
|»»»» goodsSkuId|string|false|none|货品SKU ID|none|
|»»»» goodsSkuOuterId|string|false|none|货品SKU|none|
|»»»» quantity|string|false|none|数量|none|
|»»»» boxNum|string|false|none|箱数|none|
|»»»» purchasePrice|string|false|none|采购价|none|
|»»» addedServiceList|[object]|false|none|增值服务列表|none|
|»»»» warehouseAddedServiceId|string|true|none|增值服务ID|none|
|»»»» serviceName|string|true|none|服务名称|none|
|»»»» serviceUnit|string|true|none|服务单位|stock_order-每个订单，sku-每个SKU|
|»»»» serviceFee|string|true|none|服务费用|none|
|»»» extraFee|null|false|none|额外费用|none|
|»» total|integer|true|none||none|
|»» page|integer|true|none||none|
|»» pageSize|integer|true|none||none|
|» requestLogId|integer|true|none||none|

# 开放接口/商家端/消息推送

## POST 仓库添加备注

POST /api/subscription_reveive

subscriptionType（订阅类型）：orderChatMsg

> Body 请求参数

[示例已省略，参见原始导出]

[示例已省略，参见原始导出]

### 请求参数

|名称|位置|类型|必选|中文名|说明|
|---|---|---|---|---|---|
|AppKey|header|string| 是 ||none|
|Signature|header|string| 是 ||none|
|RequestTimestamp|header|string| 是 ||none|
|x-apifox-debug|header|boolean| 否 ||none|
|body|body|object| 是 ||none|
|» changeTime|body|string| 是 | 变动时间|none|
|» subscriptionType|body|string| 是 | 类型|固定orderChatMsg|
|» data|body|object| 是 ||none|
|»» orderId|body|string| 是 | 订单ID|none|
|»» platformOrderSn|body|string| 是 | 订单号|none|
|»» from|body|string| 是 | 备注来源|account：仓库备注，customer商家端备注；目前只返回仓库备注|
|»» chatMsg|body|string| 是 | 备注内容|none|

> 返回示例

> 200 Response

[示例已省略，参见原始导出]

### 返回结果

|状态码|状态码含义|说明|数据模型|
|---|---|---|---|
|200|[OK](https://tools.ietf.org/html/rfc7231#section-6.3.1)|none|Inline|

### 返回数据结构

# 数据模型

