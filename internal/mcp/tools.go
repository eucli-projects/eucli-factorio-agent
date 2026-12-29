package mcp

// buildToolDefinitions returns the 19 golden sweet-spot MCP tool definitions
// with concise, strong JSON Schemas designed to minimize prompt tokens while
// preventing argument guesswork across models.
func buildToolDefinitions() []ToolDefinition {
	return []ToolDefinition{
		// 1-3: Session & Actor Lifecycle
		toolDef(
			"actor_list",
			"列出游戏内全部已注册 AI 工程师角色及其位置、存活状态、租约纪元与活跃任务。",
			map[string]any{},
			nil,
		),
		toolDef(
			"actor_claim",
			"认领或创建游戏内工程师角色，自动更新会话默认 actor_id + epoch 租约并按需启动心跳；设置 release=true 可释放租约。",
			map[string]any{
				"actor_id":                strProp("角色唯一标识（[a-zA-Z0-9_-]{1,32}）；已绑定会话时可省略"),
				"force":                   strProp("阵营名（默认 player）"),
				"surface":                 strProp("出生表面/星球名（默认 nauvis）"),
				"position":                posProp("期望出生坐标 {x, y}"),
				"heartbeat_timeout_ticks": intProp("失联自动停机看门狗 tick 数（如 600 = 10 秒）"),
				"reflex_enabled":          boolProp("是否开启角色自主反射保护（如躲火车/脱战反应）"),
				"release":                 boolProp("为 true 时释放角色租约（actor_release）"),
				"destroy":                 boolProp("配合 release=true 时同步销毁角色实体"),
			},
			nil,
		),
		toolDef(
			"actor_status",
			"查询指定或当前会话绑定角色的紧凑状态摘要（位置/血量/背包/手搓/跨星/当前任务）及待对账 WAL 条目。",
			map[string]any{
				"actor_id":       strProp("目标角色 ID（默认取当前会话绑定角色）"),
				"include_events": boolProp("是否附带该角色优先事件摘要"),
			},
			nil,
		),

		// 4-6: Orthogonal World Perception
		toolDef(
			"world_overview",
			"网格聚合全局总览（按 cell_size 聚合实体、星球画像、区块探索覆盖率与增量建筑索引），单次极省 Token。",
			map[string]any{
				"actor_id":               strProp("视角角色 ID（默认会话角色）"),
				"surface":                strProp("目标表面/星球名"),
				"position":               posProp("扫描中心坐标 {x, y}"),
				"radius":                 numProp("扫描半径"),
				"cell_size":              intProp("网格聚合单元边长（默认 32）"),
				"include_planet_profile": boolProp("是否包含星球重力/压力/资源画像"),
				"include_buildings":      boolProp("是否包含增量建筑索引摘要"),
				"include_production":     boolProp("是否包含产线流速统计"),
				"include_events":         boolProp("是否包含优先事件摘要"),
			},
			nil,
		),
		toolDef(
			"world_observe",
			"正交世界观测：支持范围/原型过滤、fields 字段投影、分页游标、字节上限保护与 as_of_tick 乐观快照。",
			map[string]any{
				"actor_id":  strProp("视角角色 ID（默认会话角色）"),
				"surface":   strProp("目标表面名"),
				"position":  posProp("查询中心坐标 {x, y}"),
				"center":    posProp("查询中心坐标别名 {x, y}"),
				"radius":    numProp("查询半径"),
				"area":      areaProp("矩形查询区域 {left_top, right_bottom}"),
				"name":      strProp("按单个实体原型名过滤"),
				"names":     strArrayProp("按多个实体原型名过滤"),
				"type":      strProp("按单个实体类型过滤"),
				"types":     strArrayProp("按多个实体类型过滤"),
				"force":     strProp("按阵营名过滤"),
				"fields":    strArrayProp("字段投影白名单，减少返回体积"),
				"limit":     intProp("每页最大返回实体数"),
				"cursor":    strProp("分页游标"),
				"max_bytes": intProp("单页最大字节数"),
				"max_depth": intProp("嵌套对象最大展开深度"),
			},
			nil,
		),
		toolDef(
			"entity_inspect",
			"按 unit_number 或 position 深入检查单个实体的 Factorio 2.1 状态、槽位、配方、流体管道连接口与电路连线。",
			map[string]any{
				"actor_id":    strProp("视角角色 ID（默认会话角色）"),
				"surface":     strProp("目标表面名"),
				"unit_number": intProp("目标实体唯一编号（推荐）"),
				"position":    posProp("目标实体坐标 {x, y}（未提供 unit_number 时必填）"),
				"name":        strProp("辅助按实体原型名匹配"),
				"radius":      numProp("按坐标匹配时的搜索半径"),
				"fields":      strArrayProp("字段投影白名单"),
			},
			nil,
		),
		toolDef(
			"world_snapshot",
			"双模视觉快照（返回结构化元数据 + 原生 MCP image/png 图像块）：mode=auto（默认，配置图形端 script_output_dir 时优先原生游戏截图，无头服无缝回退纯 Go 工程俯视图，默认带网格线与坐标刻度）/ schematic / native。",
			map[string]any{
				"mode":              enumProp("快照模式：auto（默认自动双模）/ schematic（工程俯视图）/ native（强制游戏原生截图）", []string{"auto", "schematic", "native"}),
				"actor_id":          strProp("视角角色 ID（默认会话角色）"),
				"surface":           strProp("目标表面/星球名"),
				"position":          posProp("视野中心坐标 {x, y}"),
				"center":            posProp("视野中心坐标别名 {x, y}"),
				"x":                 numProp("视野中心 X 坐标（与 y 成对）"),
				"y":                 numProp("视野中心 Y 坐标（与 x 成对）"),
				"area":              areaProp("矩形视野区域 {left_top, right_bottom}"),
				"width":             intProp("俯视图宽度（格数，8..64，默认 32）"),
				"height":            intProp("俯视图高度（格数，8..64，默认 32）"),
				"radius":            numProp("正方形视野半宽快捷参数（等价 width=height=radius*2）"),
				"tile_px":           intProp("每格像素尺寸（12..48，默认 24）"),
				"grid":              boolProp("是否绘制网格线与 5 格主网格（默认 true）"),
				"coords":            boolProp("是否绘制世界整数坐标刻度尺（默认 true）"),
				"legend":            boolProp("是否绘制底部图例栏（默认 true）"),
				"zoom":              numProp("native 模式缩放倍率（0.25..4.0，默认 1.0）"),
				"resolution_x":      intProp("native 模式截图像素宽度（256..2048，默认 1024）"),
				"resolution_y":      intProp("native 模式截图像素高度（256..2048，默认 1024）"),
				"show_entity_info":  boolProp("native 模式是否开启 Alt 信息覆盖层（默认 true）"),
				"script_output_dir": strProp("可选覆盖图形客户端 script-output 目录（用于 native/auto 模式）"),
			},
			nil,
		),

		// 7-15: Zero-Cheat Physical Execution & Task Lifecycle
		toolDef(
			"actor_move",
			"零作弊真实寻路移动角色到目标坐标（绝不瞬移），支持 request_id 幂等与 wait_ms 有界等待。",
			map[string]any{
				"x":          numProp("目标 X 坐标（与 y 成对，或改传 position）"),
				"y":          numProp("目标 Y 坐标（与 x 成对，或改传 position）"),
				"position":   posProp("目标坐标 {x, y}"),
				"radius":     numProp("到达判定半径（默认 1.2，范围 0.5..10）"),
				"actor_id":   strProp("目标角色 ID（默认会话角色；--lock-actor 下禁止越权）"),
				"request_id": strProp("调用方幂等键"),
				"wait_ms":    intProp("有界等待毫秒数（默认 15000，上限 30000，0 立即返回 task_id）"),
			},
			nil,
		),
		toolDef(
			"actor_mine",
			"零作弊真实耗时采矿/砍树/拆除/安全拾尸（受手长与资源距离限制），支持 wait_ms 有界等待。",
			map[string]any{
				"position":               posProp("目标位置 {x, y}"),
				"unit_number":            intProp("目标实体编号"),
				"name":                   strProp("目标实体原型名"),
				"type":                   strProp("目标实体类型（如 resource/tree）"),
				"radius":                 numProp("按位置搜索半径"),
				"count":                  intProp("资源挖掘数量（默认 1）"),
				"allow_foreign_building": boolProp("是否允许拆除他人建筑（默认 false）"),
				"actor_id":               strProp("目标角色 ID"),
				"request_id":             strProp("调用方幂等键"),
				"wait_ms":                intProp("有界等待毫秒数（默认 15000，上限 30000）"),
			},
			nil,
		),
		toolDef(
			"actor_craft",
			"零作弊原生手搓配方（校验解锁与背包原料），支持 wait_ms 有界等待。",
			map[string]any{
				"recipe":     strProp("配方原型名"),
				"count":      intProp("制造数量（默认 1，须 >= 1）"),
				"actor_id":   strProp("目标角色 ID"),
				"request_id": strProp("调用方幂等键"),
				"wait_ms":    intProp("有界等待毫秒数（默认 15000，上限 30000）"),
			},
			[]string{"recipe"},
		),
		toolDef(
			"actor_place",
			"零作弊实体建造：支持 single 单点与 line 直线铺设、2.1 品质保留、fast_replace 与 as_of_tick 脏格乐观锁。",
			map[string]any{
				"name":           strProp("实体原型名"),
				"position":       posProp("放置坐标 {x, y}（line 模式为起点）"),
				"direction":      anyProp("朝向（north/east/south/west 或 0..15）"),
				"mode":           enumProp("放置模式（默认 single）", []string{"single", "line"}),
				"count":          intProp("line 模式放置数量（1..64）"),
				"step":           numProp("line 模式步进格距（默认 1）"),
				"line_direction": anyProp("line 模式延伸方向（默认同 direction）"),
				"fast_replace":   boolProp("是否允许快速替换同组实体"),
				"quality":        strProp("2.1 物品品质（如 normal/uncommon/rare/epic/legendary）"),
				"as_of_tick":     intProp("16x16 脏格乐观并发锁基准 tick"),
				"actor_id":       strProp("目标角色 ID"),
				"request_id":     strProp("调用方幂等键"),
			},
			[]string{"name", "position"},
		),
		toolDef(
			"actor_transfer",
			"零作弊角色背包与实体间物品装卸（put 放入 / take 取出），默认受主基地物资零窃取保护。",
			map[string]any{
				"op":                enumProp("装卸方向：put 放入实体 / take 从实体取出", []string{"put", "take"}),
				"item":              strProp("物品原型名"),
				"count":             intProp("装卸数量（>= 1）"),
				"unit_number":       intProp("目标实体编号"),
				"position":          posProp("目标实体坐标 {x, y}"),
				"name":              strProp("目标实体原型名"),
				"inventory":         enumProp("指定目标栏位", []string{"auto", "fuel", "input", "output", "chest", "ammo"}),
				"quality":           strProp("2.1 物品品质（默认 normal）"),
				"allow_base_supply": boolProp("显式允许从受保护主基地物资箱取物（默认 false）"),
				"actor_id":          strProp("目标角色 ID"),
				"request_id":        strProp("调用方幂等键"),
			},
			[]string{"op", "item", "count"},
		),
		toolDef(
			"actor_configure",
			"实体配置与高级物理动作统一入口：配配方/旋转/过滤/电路连线/标拆/研究队列/虚影施工/维修/载具/跨星/急停与复位。",
			map[string]any{
				"op": enumProp("操作类型", []string{
					"set_recipe", "rotate", "set_filter", "wire_connect", "wire_disconnect",
					"deconstruct", "research_queue", "set_reflex", "construct", "repair",
					"vehicle_enter", "vehicle_exit", "vehicle_drive",
					"space_travel", "emergency_stop", "emergency_reset",
				}),
				"unit_number":            intProp("目标实体编号"),
				"position":               posProp("目标坐标 / 虚影施工中心 / 火箭发射井坐标"),
				"silo_position":          posProp("space_travel 火箭发射井坐标 {x, y}"),
				"name":                   strProp("目标实体原型名"),
				"surface":                strProp("目标表面名"),
				"recipe":                 strProp("set_recipe 配方名"),
				"quality":                strProp("2.1 品质名"),
				"reverse":                boolProp("rotate 是否逆时针"),
				"index":                  intProp("set_filter 槽位索引"),
				"filter":                 strProp("set_filter 过滤物品名"),
				"wire":                   strProp("电路线型（circuit_red / circuit_green）"),
				"target_unit_number":     intProp("电路接线对端实体编号"),
				"target_position":        posProp("电路接线对端坐标"),
				"technology":             strProp("research_queue 科技名"),
				"cancel":                 boolProp("research_queue 是否取消当前研究"),
				"reflex_enabled":         boolProp("set_reflex 开关角色自主反射保护"),
				"radius":                 numProp("construct 虚影施工半径"),
				"acceleration":           strProp("vehicle_drive 加速状态"),
				"steering":               strProp("vehicle_drive 转向状态"),
				"ticks":                  intProp("vehicle_drive 持续 tick 数"),
				"travel_op":              enumProp("space_travel 子操作", []string{"status", "board_rocket", "land_on_planet"}),
				"platform":               strProp("space_travel 目标太空平台名"),
				"platform_index":         intProp("space_travel 目标太空平台索引"),
				"reason":                 strProp("emergency_stop / emergency_reset 原因"),
				"allow_foreign_building": boolProp("deconstruct 是否允许标记他人建筑"),
				"actor_id":               strProp("目标角色 ID"),
				"request_id":             strProp("调用方幂等键"),
				"wait_ms":                intProp("construct/repair/vehicle_drive 有界等待毫秒数"),
			},
			[]string{"op"},
		),
		toolDef(
			"task_wait",
			"在独立只读通道上有界等待 task_id 完成或返回最新进度（绝不阻塞 task_cancel 优先槽）。",
			map[string]any{
				"task_id": strProp("异步任务 ID"),
				"wait_ms": intProp("最大等待毫秒数（默认 15000，上限 30000，0 立即查询）"),
			},
			[]string{"task_id"},
		),
		toolDef(
			"task_cancel",
			"经传输层独立预留优先取消槽执行（永不被 task_wait 占满阻塞），毫秒级取消任务或触发 emergency_stop 全局急停。",
			map[string]any{
				"actor_id":        strProp("目标角色 ID（默认会话角色；--lock-actor 下禁止越权）"),
				"reason":          strProp("取消或急停原因"),
				"cancel_crafting": boolProp("是否同时清空该角色手搓队列"),
				"emergency_stop":  boolProp("为 true 时触发全局 emergency_stop 急停全部角色"),
				"emergency_reset": boolProp("为 true 时解除全局急停状态"),
			},
			nil,
		),
		toolDef(
			"task_resume",
			"对断连后处于 uncertain 状态的写操作 request_id 执行严格只读 WAL 对账收敛（绝不盲目重放写操作）；未传 request_id 时列出全部待对账条目。",
			map[string]any{
				"request_id": strProp("待对账的原始 request_id（省略时列出所有 uncertain 条目）"),
				"actor_id":   strProp("列表模式按角色过滤"),
			},
			nil,
		),

		// 16-18: Blueprint, Ghost Planning & Offline 2.1 Compute
		toolDef(
			"blueprint_plan",
			"蓝图离线编解码与游戏内零破坏虚影规划/空间诊断：支持 decode/encode/place_ghosts/remove_ghosts/mark_deconstruction/get_occupancy/trace_belt/check_train_stop/find_buildable/annotate/queue_submit。",
			map[string]any{
				"op": enumProp("操作类型", []string{
					"decode", "encode", "place_ghosts", "remove_ghosts", "mark_deconstruction",
					"get_occupancy", "trace_belt", "check_train_stop", "find_buildable",
					"annotate", "queue_submit",
				}),
				"blueprint":         strProp("Factorio 蓝图字符串（0...）"),
				"include_raw":       boolProp("decode 时是否返回原始解压 JSON"),
				"raw":               objProp("encode 时的蓝图原始 JSON 对象"),
				"entities":          arrayObjProp("place_ghosts 虚影实体列表"),
				"ghosts":            arrayObjProp("虚影定义列表（兼容 ghosts 字段）"),
				"dry_run":           boolProp("预演模式（不落地写盘或改动世界）"),
				"plan_id":           strProp("规划批次标识（用于安全定向 remove_ghosts）"),
				"names":             strArrayProp("实体原型名白名单（用于定向 remove_ghosts/mark_deconstruction）"),
				"positions":         arrayObjProp("目标坐标列表 [{x, y}]（用于定向 remove_ghosts）"),
				"position":          posProp("锚点或查询中心坐标 {x, y}"),
				"area":              areaProp("作用矩形区域 {left_top, right_bottom}"),
				"radius":            numProp("搜索或标注半径"),
				"width":             numProp("find_buildable 占位宽度"),
				"height":            numProp("find_buildable 占位高度"),
				"size":              anyProp("find_buildable 方形尺寸或 {x, y}"),
				"direction":         anyProp("蓝图旋转朝向"),
				"surface":           strProp("目标表面名"),
				"entity_name":       strProp("find_buildable 待选址实体原型名"),
				"unit_number":       intProp("trace_belt / check_train_stop / annotate 目标实体编号"),
				"text":              strProp("annotate 标注文本"),
				"tag":               strProp("annotate 标注标签键"),
				"clear":             boolProp("annotate 是否清除已有标注"),
				"ttl_ticks":         intProp("annotate 标注存活 tick 数"),
				"color":             anyProp("annotate 标注颜色（{r,g,b,a} 或名称）"),
				"steps":             arrayObjProp("queue_submit 声明式短队列步骤列表"),
				"expected_revision": intProp("queue_submit 预期修订号"),
				"guards":            anyProp("queue_submit 前置安全守卫条件"),
				"as_of_tick":        intProp("16x16 脏格乐观锁基准 tick"),
				"actor_id":          strProp("目标角色 ID"),
				"request_id":        strProp("调用方幂等键"),
			},
			[]string{"op"},
		),
		toolDef(
			"calc_production",
			"Factorio 2.1 + Space Age 纯离线产线算力：支持单配方配比（mode=ratio）与星球感知全产线拓扑求解（mode=chain）。",
			map[string]any{
				"mode":              enumProp("计算模式：ratio 单配方 / chain 全产线", []string{"ratio", "chain"}),
				"recipe":            strProp("ratio 模式必填配方名"),
				"target_product":    strProp("ratio 模式多产物时指定目标产物名"),
				"target_item":       strProp("chain 模式必填目标物品/流体名"),
				"target_per_sec":    numProp("目标每秒产出速率（> 0）"),
				"machine":           strProp("ratio 模式指定机器原型名"),
				"quality":           strProp("2.1 品质名"),
				"modules":           strArrayProp("ratio 模式机器插件列表"),
				"beacon":            strProp("ratio 模式信标原型名"),
				"beacon_count":      intProp("ratio 模式影响信标数量"),
				"beacon_modules":    strArrayProp("ratio 模式信标插件列表"),
				"planet":            strProp("chain 模式目标星球（如 nauvis/vulcanus/fulgora/gleba）"),
				"recipe_selections": strMapProp("chain 模式按物品名显式覆写配方"),
				"allow_recycling":   boolProp("chain 模式是否允许回收配方兜底"),
				"max_depth":         intProp("chain 模式最大展开深度"),
			},
			[]string{"mode", "target_per_sec"},
		),
		toolDef(
			"proto_query",
			"Factorio 2.1 + Space Age 纯离线原型百科查询：支持配方摘要（mode=recipe）与原型字段投影（mode=lookup）。",
			map[string]any{
				"mode":   enumProp("查询模式：recipe 配方摘要 / lookup 原型字段投影", []string{"recipe", "lookup"}),
				"name":   strProp("配方名或原型名"),
				"type":   strProp("lookup 模式必填原型类别（如 item/recipe/assembling-machine/planet/resource）"),
				"fields": strArrayProp("lookup 模式字段投影白名单"),
			},
			[]string{"mode", "name"},
		),
	}
}

func toolDef(name, desc string, props map[string]any, required []string) ToolDefinition {
	schema := map[string]any{
		"type":       "object",
		"properties": props,
	}
	if len(required) > 0 {
		schema["required"] = required
	}
	return ToolDefinition{
		Name:        name,
		Description: desc,
		InputSchema: schema,
	}
}

func strProp(desc string) map[string]any {
	return map[string]any{"type": "string", "description": desc}
}

func numProp(desc string) map[string]any {
	return map[string]any{"type": "number", "description": desc}
}

func intProp(desc string) map[string]any {
	return map[string]any{"type": "integer", "description": desc}
}

func boolProp(desc string) map[string]any {
	return map[string]any{"type": "boolean", "description": desc}
}

func anyProp(desc string) map[string]any {
	return map[string]any{"description": desc}
}

func objProp(desc string) map[string]any {
	return map[string]any{"type": "object", "description": desc}
}

func enumProp(desc string, values []string) map[string]any {
	return map[string]any{"type": "string", "enum": values, "description": desc}
}

func strArrayProp(desc string) map[string]any {
	return map[string]any{
		"type":        "array",
		"items":       map[string]any{"type": "string"},
		"description": desc,
	}
}

func arrayObjProp(desc string) map[string]any {
	return map[string]any{
		"type":        "array",
		"items":       map[string]any{"type": "object"},
		"description": desc,
	}
}

func strMapProp(desc string) map[string]any {
	return map[string]any{
		"type":                 "object",
		"additionalProperties": map[string]any{"type": "string"},
		"description":          desc,
	}
}

func posProp(desc string) map[string]any {
	return map[string]any{
		"type":        "object",
		"description": desc,
		"properties": map[string]any{
			"x": map[string]any{"type": "number"},
			"y": map[string]any{"type": "number"},
		},
		"required": []string{"x", "y"},
	}
}

func areaProp(desc string) map[string]any {
	return map[string]any{
		"type":        "object",
		"description": desc,
		"properties": map[string]any{
			"left_top":     posProp("左上角坐标"),
			"right_bottom": posProp("右下角坐标"),
		},
		"required": []string{"left_top", "right_bottom"},
	}
}
