import 'package:flutter_riverpod/flutter_riverpod.dart';

import 'dart:convert';

import '../../../../domain/entities/outfit_recommendation.dart';
import '../../../../core/api/api_client.dart';
import '../../../../presentation/providers/session_provider.dart';
import '../../../../utils/logger.dart';

/// Запись запланированного образа
class PlannedOutfit {
  final String id;
  final String recommendationId;
  final DateTime date;
  final String? title;
  final String? description;
  final List<String>? items;

  const PlannedOutfit({
    required this.id,
    required this.recommendationId,
    required this.date,
    this.title,
    this.description,
    this.items,
  });

  PlannedOutfit copyWith({
    String? id,
    String? recommendationId,
    DateTime? date,
    String? title,
    String? description,
    List<String>? items,
  }) {
    return PlannedOutfit(
      id: id ?? this.id,
      recommendationId: recommendationId ?? this.recommendationId,
      date: date ?? this.date,
      title: title ?? this.title,
      description: description ?? this.description,
      items: items ?? this.items,
    );
  }
}

/// Состояние загрузки и рекомендаций
enum RecommendationsLoadStatus { initial, loading, success, error }

/// Состояние рекомендаций
class RecommendationsState {
  final List<OutfitRecommendation> recommendations;
  final RecommendationsLoadStatus status;
  final String? error;
  final Set<String> usedIds;
  final Set<String> likedIds;
  final Map<DateTime, PlannedOutfit> plannedOutfits;
  final bool isGenerating;

  const RecommendationsState({
    this.recommendations = const [],
    this.status = RecommendationsLoadStatus.initial,
    this.error,
    this.usedIds = const {},
    this.likedIds = const {},
    this.plannedOutfits = const {},
    this.isGenerating = false,
  });

  RecommendationsState copyWith({
    List<OutfitRecommendation>? recommendations,
    RecommendationsLoadStatus? status,
    String? error,
    Set<String>? usedIds,
    Set<String>? likedIds,
    Map<DateTime, PlannedOutfit>? plannedOutfits,
    bool? isGenerating,
  }) {
    return RecommendationsState(
      recommendations: recommendations ?? this.recommendations,
      status: status ?? this.status,
      error: error ?? (status == null ? this.error : null),
      usedIds: usedIds ?? this.usedIds,
      likedIds: likedIds ?? this.likedIds,
      plannedOutfits: plannedOutfits ?? this.plannedOutfits,
      isGenerating: isGenerating ?? this.isGenerating,
    );
  }

  bool isUsed(String id) => usedIds.contains(id);

  /// Получить использованные рекомендации
  List<OutfitRecommendation> getUsed() {
    return recommendations.where((r) => usedIds.contains(r.id)).toList();
  }

  /// Получить запланированные образы на дату
  PlannedOutfit? getPlannedOutfit(DateTime date) {
    final normalizedDate = DateTime(date.year, date.month, date.day);
    return plannedOutfits[normalizedDate];
  }

  /// Получить все запланированные образы
  List<PlannedOutfit> getAllPlannedOutfits() {
    return plannedOutfits.values.toList();
  }

  /// Получить запланированные образы на неделю
  List<PlannedOutfit> getPlannedForWeek(DateTime startDate) {
    final start = DateTime(startDate.year, startDate.month, startDate.day);
    final end = start.add(const Duration(days: 6));

    return plannedOutfits.values
        .where(
          (outfit) =>
              outfit.date.isAfter(start.subtract(const Duration(days: 1))) &&
              outfit.date.isBefore(end.add(const Duration(days: 1))),
        )
        .toList()
      ..sort((a, b) => a.date.compareTo(b.date));
  }
}

/// Провайдер рекомендаций (использует глобальный ApiClient)
final recommendationsProvider =
    StateNotifierProvider<RecommendationsNotifier, RecommendationsState>((ref) {
      final apiClient = ref.watch(apiClientProvider);
      return RecommendationsNotifier(apiClient: apiClient);
    });

class RecommendationsNotifier extends StateNotifier<RecommendationsState> {
  final ApiClient _apiClient;
  int _loadVersion = 0;

  RecommendationsNotifier({required ApiClient apiClient})
    : _apiClient = apiClient,
      super(const RecommendationsState()) {
    loadRecommendations();
  }

  /// Загрузить рекомендации с API
  Future<void> loadRecommendations() async {
    if (state.isGenerating) return;
    final version = ++_loadVersion;
    state = state.copyWith(status: RecommendationsLoadStatus.loading);

    try {
      // GET /api/v1/recommendations?limit=5 - получаем последние 5 рекомендаций
      final response = await _apiClient.get(
        '/api/v1/recommendations',
        params: {'limit': '5'},
      );

      if (!mounted || version != _loadVersion) return;
      if (response.statusCode == 200) {
        final rawData = response.data is Map
            ? response.data as Map<String, dynamic>
            : jsonDecode(response.data.toString()) as Map<String, dynamic>;
        final items =
            rawData['recommendations'] as List<dynamic>? ??
            rawData['items'] as List<dynamic>? ??
            [];

        final recommendations = items
            .map(
              (item) =>
                  OutfitRecommendation.fromJson(item as Map<String, dynamic>),
            )
            .toList();

        state = state.copyWith(
          recommendations: recommendations,
          status: RecommendationsLoadStatus.success,
          error: null,
        );
      } else {
        state = state.copyWith(
          status: RecommendationsLoadStatus.error,
          error: 'Ошибка загрузки рекомендаций (${response.statusCode})',
        );
      }
    } catch (_) {
      if (!mounted || version != _loadVersion) return;
      state = state.copyWith(
        status: RecommendationsLoadStatus.error,
        error: 'Ошибка загрузки рекомендаций',
      );
    }
  }

  /// Отметить рекомендацию как использованную
  void markAsUsed(String id) {
    final usedIds = Set<String>.from(state.usedIds);
    usedIds.add(id);
    state = state.copyWith(usedIds: usedIds);
  }

  /// Запланировать образ на дату
  PlannedOutfit? planOutfit({
    required String recommendationId,
    required DateTime date,
    String? title,
    String? description,
  }) {
    if (state.recommendations.isEmpty) return null;
    final recommendation = state.recommendations.firstWhere(
      (r) => r.id == recommendationId,
      orElse: () => state.recommendations.first,
    );
    if (recommendation.id != recommendationId) return null;

    final normalizedDate = DateTime(date.year, date.month, date.day);
    final plannedOutfit = PlannedOutfit(
      id: DateTime.now().millisecondsSinceEpoch.toString(),
      recommendationId: recommendationId,
      date: normalizedDate,
      title: title ?? recommendation.title,
      description: description ?? recommendation.description,
      items: recommendation.recommendedItems,
    );

    final plannedOutfits = Map<DateTime, PlannedOutfit>.from(
      state.plannedOutfits,
    );
    plannedOutfits[normalizedDate] = plannedOutfit;

    state = state.copyWith(plannedOutfits: plannedOutfits);
    return plannedOutfit;
  }

  /// Отменить запланированный образ
  void cancelPlannedOutfit(DateTime date) {
    final normalizedDate = DateTime(date.year, date.month, date.day);
    final plannedOutfits = Map<DateTime, PlannedOutfit>.from(
      state.plannedOutfits,
    );
    plannedOutfits.remove(normalizedDate);
    state = state.copyWith(plannedOutfits: plannedOutfits);
  }

  /// Сгенерировать новую рекомендацию через API
  Future<OutfitRecommendation?> generateRecommendation({
    required double latitude,
    required double longitude,
    String? occasion,
  }) async {
    if (state.isGenerating) return null;
    // Поздний ответ на предыдущий GET не должен затереть новый образ.
    _loadVersion++;
    state = state.copyWith(
      isGenerating: true,
      status: RecommendationsLoadStatus.loading,
    );
    try {
      final response = await _apiClient.post(
        '/api/v1/recommendations',
        data: {
          'latitude': latitude,
          'longitude': longitude,
          if (occasion != null) 'occasion': occasion,
        },
      );
      if (!mounted) return null;
      if (response.statusCode != 200 && response.statusCode != 201) {
        state = state.copyWith(
          isGenerating: false,
          status: RecommendationsLoadStatus.error,
          error: _getUserMessage(response.statusCode),
        );
        return null;
      }
      final raw = response.data is String
          ? jsonDecode(response.data as String)
          : response.data;
      final data = raw['recommendation'] ?? raw;
      final recommendation = OutfitRecommendation.fromJson(
        data as Map<String, dynamic>,
      );
      if (recommendation.id?.isNotEmpty != true) {
        throw const FormatException('Missing recommendation ID');
      }
      state = state.copyWith(
        recommendations: [
          recommendation,
          ...state.recommendations.where((r) => r.id != recommendation.id),
        ].take(5).toList(),
        status: RecommendationsLoadStatus.success,
        isGenerating: false,
      );
      return recommendation;
    } catch (e) {
      if (!mounted) return null;
      state = state.copyWith(
        status: RecommendationsLoadStatus.error,
        error: _getExceptionMessage(e),
        isGenerating: false,
      );
      return null;
    }
  }

  /// Понятное сообщение для пользователя по коду ошибки
  String _getUserMessage(int? statusCode) {
    switch (statusCode) {
      case 500:
        return 'Сервис временно недоступен. Попробуйте через минуту';
      case 502:
      case 503:
        return 'Сервер перегружен. Подождите немного';
      case 401:
        return 'Сессия истекла. Войдите заново';
      case 400:
        return 'Неверные данные запроса';
      case 429:
        return 'Слишком много запросов. Подождите';
      default:
        return 'Ошибка соединения ($statusCode)';
    }
  }

  /// Понятное сообщение для исключений
  String _getExceptionMessage(Object e) {
    if (e is UnauthorizedException) return _getUserMessage(401);
    if (e is NetworkException) return e.message;
    final msg = e.toString().toLowerCase();
    if (msg.contains('socket') ||
        msg.contains('network') ||
        msg.contains('connection')) {
      return 'Нет соединения с интернетом';
    }
    if (msg.contains('timeout')) {
      return 'Время ожидания истекло. Попробуйте снова';
    }
    return 'Что-то пошло не так. Попробуйте снова';
  }

  /// Удалить рекомендацию (локально + сервер)
  Future<void> removeRecommendation(String id) async {
    // Сначала удаляем локально для мгновенного UX
    final recommendations = state.recommendations
        .where((r) => r.id != id)
        .toList();
    state = state.copyWith(recommendations: recommendations);

    // Затем отправляем DELETE на сервер
    try {
      await _apiClient.delete('/api/v1/recommendations/$id');
      AppLogger.info(
        '[RecommendationsProvider] 🗑️ Рекомендация удалена с сервера: $id',
      );
    } catch (e) {
      AppLogger.error(
        '[RecommendationsProvider] ⚠️ Ошибка удаления с сервера: $e',
      );
    }
  }

  /// Перезагрузить рекомендации
  Future<void> refresh() async {
    await loadRecommendations();
  }

  /// Получить рекомендацию на сегодня в часовом поясе устройства.
  OutfitRecommendation? getTodayRecommendation() {
    final today = DateTime.now();
    for (final rec in state.recommendations) {
      final created = rec.createdAt?.toLocal();
      if (created != null &&
          created.year == today.year &&
          created.month == today.month &&
          created.day == today.day) {
        return rec;
      }
    }
    return null;
  }

  /// Получить рекомендации по погоде
  List<OutfitRecommendation> getByWeather(String condition) {
    return state.recommendations
        .where(
          (r) => r.weatherCondition?.toLowerCase() == condition.toLowerCase(),
        )
        .toList();
  }

  /// Получить использованные рекомендации
  List<OutfitRecommendation> getUsed() {
    return state.recommendations
        .where((r) => state.usedIds.contains(r.id))
        .toList();
  }

  /// Переключить лайк рекомендации
  void toggleLike(String id) {
    final likedIds = Set<String>.from(state.likedIds);
    if (likedIds.contains(id)) {
      likedIds.remove(id);
    } else {
      likedIds.add(id);
    }
    state = state.copyWith(likedIds: likedIds);
  }
}

/// Провайдер для получения отфильтрованных рекомендаций
final filteredRecommendationsProvider = Provider<List<OutfitRecommendation>>((
  ref,
) {
  final state = ref.watch(recommendationsProvider);
  return state.recommendations;
});

/// Провайдер для получения статистики рекомендаций
final recommendationsStatsProvider = Provider<Map<String, int>>((ref) {
  final state = ref.watch(recommendationsProvider);
  return {
    'total': state.recommendations.length,
    'planned': state.plannedOutfits.length,
    'used': state.usedIds.length,
  };
});
