package main

import (
	"context"
	agentconfig "cybertown/internal/agent/config"
	"cybertown/internal/agent/engine"
	"cybertown/internal/director"
	"cybertown/internal/game"
	"cybertown/internal/game/actor"
	"cybertown/internal/game/inventory"
	"cybertown/internal/game/memory"
	gamenegotiation "cybertown/internal/game/negotiation"
	"cybertown/internal/game/repair"
	"cybertown/internal/game/storage"
	"cybertown/internal/game/transport"
	worldstate "cybertown/internal/game/world"
	"cybertown/internal/negotiation"
	"cybertown/internal/npc"
	"cybertown/internal/rouster"
	"database/sql"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"time"

	"github.com/anthropics/anthropic-sdk-go"
	"github.com/gin-gonic/gin"
)

func main() {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	config, err := worldstate.LoadTownConfig("config/town/town.json")
	if err != nil {
		log.Fatal(err)
	}

	db, err := storage.OpenDatabase(ctx, "data/game.db")
	if err != nil {
		log.Fatal(err)
	}
	defer db.Close()

	if err := gamenegotiation.InitDiscussion(ctx, db); err != nil {
		log.Fatalf("initialize discussion: %v", err)
	}

	gameService := game.NewService(db)

	err = worldstate.InitWorld(ctx, db, config)
	if err != nil {
		log.Fatal(err)
	}

	err = transport.InitTransport(ctx, db, config.World.ID)
	if err != nil {
		log.Fatal(err)
	}

	err = inventory.InitNPCInventory(ctx, db, config.World.ID)
	if err != nil {
		log.Fatal(err)
	}
	if err := worldstate.InitAdditionalNPC(ctx, db, config, "porter"); err != nil {
		log.Fatal(err)
	}
	if err := transport.InitCapabilities(ctx, db, config.World.ID, "config/town/transport-options.json"); err != nil {
		log.Fatalf("initialize transport capabilities: %v", err)
	}
	if err := transport.InitRoutes(ctx, db, config.World.ID, "config/town/transport_routes.json"); err != nil {
		log.Fatalf("initialize transport routes: %v", err)
	}

	if err := repair.ValidateRepairMethods(); err != nil {
		log.Fatalf("validate repair methods: %v", err)
	}
	repairWorld, err := worldstate.GetWorld(ctx, db, config.World.ID)
	if err != nil {
		log.Fatalf("load repair world: %v", err)
	}
	// Initial personal preference, not an external contract or a player commitment.
	// Persisted only once: restart must not extend the existing deadline.
	neededBy := repairWorld.GameTime.Add(90 * time.Minute)
	repairNeed, err := repair.InitRepairNeed(ctx, db, repair.RepairNeed{
		WorldID: config.World.ID, CartID: transport.AbandonedCartID, PayerNPCID: "merchant",
		Purpose:  "恢复货车的运输能力，运回现场剩余的铁矿。",
		NeededBy: &neededBy, DeadlineKind: repair.DeadlinePreferred,
		PreferredPriceCoins: 4, MaxPriceCoins: 6, Priority: repair.PriorityCost,
		Source: "initial_repair_need_v1：马丁自己的用车计划与维修预算。", Revision: 1,
	})
	if err != nil {
		log.Fatalf("initialize repair need: %v", err)
	}
	log.Printf("repair need loaded payer=%s revision=%d methods=%d", repairNeed.PayerNPCID, repairNeed.Revision, len(repair.RepairMethods()))

	repairJob, err := repair.GetActiveRepairJob(
		ctx,
		db,
		config.World.ID,
		transport.AbandonedCartID,
	)

	switch {
	case errors.Is(err, sql.ErrNoRows):
		fmt.Println("货车当前没有正在进行的维修")

	case err != nil:
		log.Fatal(err)

	default:
		fmt.Printf(
			"维修任务：%s，维修者：%s，预计完成：%s\n",
			repairJob.ID,
			repairJob.WorkerNPCID,
			repairJob.FinishAt.Format("2006-01-02 15:04:05"),
		)
	}

	cart, err := transport.GetCart(
		ctx,
		db,
		config.World.ID,
		transport.AbandonedCartID,
	)
	if err != nil {
		log.Fatal(err)
	}

	stock, err := transport.GetCargoStock(
		ctx,
		db,
		config.World.ID,
		transport.CargoLocationCartSite,
		transport.IronOreItemID,
	)
	if err != nil {
		log.Fatal(err)
	}

	fmt.Printf(
		"货车：%s，状态：%s，载重：%d 千克，现场铁矿：%d 千克\n",
		cart.ID,
		cart.RepairStatus,
		cart.CapacityKg,
		stock.QuantityKg,
	)

	world, err := worldstate.GetWorld(ctx, db, config.World.ID)
	if err != nil {
		log.Fatal(err)
	}

	fmt.Printf(
		"推进前：%s，版本：%d\n",
		world.GameTime.Format("2006-01-02 15:04:05"),
		world.Revision,
	)

	fmt.Println("世界初始化完成，已有存档保持不变")

	fmt.Printf("配置加载成功：世界=%s，玩家=%d，NPC=%d\n",
		config.World.ID,
		len(config.Players),
		len(config.NPCs))

	fmt.Println("数据库表结构已创建：data/game.db")

	player, err := actor.GetPlayer(ctx, db, "town-1", "player-1")
	if err != nil {
		log.Fatal(err)
	}

	fmt.Printf(
		"玩家：%s，场景：%s，位置：(%.2f, %.2f)，楼层：%d，版本：%d\n",
		player.Name,
		player.SceneID,
		player.Position.X,
		player.Position.Y,
		player.Floor,
		player.Revision,
	)

	meetingRoute, err := gamenegotiation.LoadNegotiationMeetingRoute(
		"config/town/negotiation_meeting.json",
	)
	if err != nil {
		log.Fatalf("load meeting route: %v", err)
	}

	chatConfig, err := agentconfig.GameEngineConfig([]string{"npc"}, 512, 3, 45*time.Second)
	if err != nil {
		log.Fatal(err)
	}
	directorTokens, err := agentconfig.EnvMaxTokens("DIRECTOR_MAX_TOKENS", 1024)
	if err != nil {
		log.Fatal(err)
	}
	directorConfig, err := agentconfig.GameEngineConfig([]string{"director"}, directorTokens, 1, 60*time.Second)
	if err != nil {
		log.Fatal(err)
	}
	discussionTokens, err := agentconfig.EnvMaxTokens("DISCUSSION_MAX_TOKENS", 1024)
	if err != nil {
		log.Fatal(err)
	}
	meetingConfig, err := agentconfig.GameEngineConfig([]string{"negotiation_invitation", "negotiation_discussion"}, discussionTokens, 1, 60*time.Second)
	if err != nil {
		log.Fatal(err)
	}
	fixedPrefix, err := agentconfig.RepairPrefixFromEnv()
	if err != nil {
		log.Fatal(err)
	}
	agentconfig.ConfigureArkPrefix(&meetingConfig, fixedPrefix)
	agentconfig.ConfigureArkPrefix(&directorConfig, fixedPrefix)
	for _, c := range []engine.Config{chatConfig, directorConfig, meetingConfig} {
		for task, route := range c.Routes {
			log.Printf("model route task=%s primary=%s fallback=%s", task, route.Model, route.Fallback)
		}
	}
	npcEngine, err := engine.New(
		&engine.LLM{
			Client: &agentconfig.Client,
		},
		chatConfig,
		engine.ToolDefinitions,
		map[string]map[string]engine.ToolHandler{
			"npc": npc.BuildToolHandlers(db),
		},
	)
	if err != nil {
		log.Fatalf("create NPC engine: %v", err)
	}
	npcAgent := &npc.Agent{Engine: npcEngine}
	dialogueService, err := npc.NewDialogueService(
		ctx,
		db,
		npcAgent,
	)
	if err != nil {
		log.Fatalf("create dialogue service: %v", err)
	}
	memoryService, closeMemory, err := memory.NewFromEnv(ctx, db)
	if err != nil {
		log.Fatalf("create game memory: %v", err)
	}
	defer closeMemory()
	npcAgent.Memory = memoryService
	log.Printf("game long-term memory ready vector_enabled=%t", memoryService.Index != nil)

	directorEngine, err := engine.New(
		&engine.LLM{
			Client: &agentconfig.Client,
		},
		directorConfig,
		map[string][]anthropic.ToolUnionParam{
			"director": {},
		},
		map[string]map[string]engine.ToolHandler{
			"director": {},
		},
	)
	if err != nil {
		log.Fatalf("create director engine: %v", err)
	}

	invitationEngine, err := engine.New(
		&engine.LLM{
			Client: &agentconfig.Client,
		},
		meetingConfig,
		map[string][]anthropic.ToolUnionParam{
			"negotiation_invitation": {},
			"negotiation_discussion": {},
		},
		map[string]map[string]engine.ToolHandler{
			"negotiation_invitation": {},
			"negotiation_discussion": {},
		},
	)
	if err != nil {
		log.Fatalf("create invitation engine: %v", err)
	}

	workerCtx, stopWorker := context.WithCancel(context.Background())
	memoryDone := make(chan struct{})
	go func() { defer close(memoryDone); memoryService.Run(workerCtx) }()

	recoverCtx, cancelRecovery := context.WithTimeout(
		workerCtx,
		5*time.Second,
	)
	err = repair.RecoverRepairCoordination(recoverCtx, db)
	if err == nil {
		err = gamenegotiation.RecoverNegotiationInvitations(recoverCtx, db)
	}
	if err == nil {
		err = gamenegotiation.RecoverDiscussions(recoverCtx, db)
	}
	if err == nil {
		err = transport.RecoverFollowups(recoverCtx, db)
	}
	cancelRecovery()
	if err != nil {
		stopWorker()
		log.Fatalf("recover background events: %v", err)
	}

	directorService := &director.Service{
		DB:        db,
		Engine:    directorEngine,
		NPCEngine: invitationEngine,
	}

	workerDone := make(chan struct{})

	go func() {
		defer close(workerDone)
		directorService.Run(workerCtx)
	}()

	negotiationService := &negotiation.Service{
		DB: db,
		Agent: &npc.Agent{
			Engine: invitationEngine,
			Memory: memoryService,
		},
		Director:     directorService,
		MeetingRoute: meetingRoute,
	}

	negotiationDone := make(chan struct{})

	go func() {
		defer close(negotiationDone)
		negotiationService.Run(workerCtx)
	}()

	movementDone := make(chan struct{})

	go func() {
		defer close(movementDone)

		negotiationService.RunMovement(
			workerCtx,
			config.World.ID,
		)
	}()

	defer func() {
		stopWorker()
		<-workerDone
		<-negotiationDone
		<-movementDone
		<-memoryDone
	}()

	r := gin.Default()
	rouster.SetUpRousters(r, db, gameService, dialogueService)

	serverAddr := os.Getenv("SERVER_ADDR")
	if serverAddr == "" {
		serverAddr = "127.0.0.1:18080"
	}

	server := &http.Server{
		Addr:              serverAddr,
		Handler:           r,
		ReadHeaderTimeout: 5 * time.Second,
	}

	log.Printf("game server listening on http://%s", serverAddr)

	err = server.ListenAndServe()
	if err != nil && !errors.Is(err, http.ErrServerClosed) {
		log.Printf("HTTP server stopped: %v", err)
	}

}
