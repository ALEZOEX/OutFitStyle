import 'package:dio/dio.dart';
import 'package:shared_preferences/shared_preferences.dart';
import 'package:firebase_auth/firebase_auth.dart';
import 'package:outfitstyle_client/src/core/api/api_config.dart';
import 'package:flutter/foundation.dart' show kIsWeb;

import 'dart:developer' as developer;

import '../../utils/logger.dart';
import 'web_token_storage_selector.dart';
import 'web_token_helper_selector.dart';

/// ApiClient — HTTP клиент для авторизованных запросов
///
/// Сначала используем токен сервера. При его отсутствии запрашиваем Firebase ID Token.
class ApiClient {
  late final Dio _dio;
  final SharedPreferences? _sharedPreferences;
  final FirebaseAuth _firebaseAuth;

  ApiClient({SharedPreferences? sharedPreferences, FirebaseAuth? firebaseAuth})
    : _sharedPreferences = sharedPreferences,
      _firebaseAuth = firebaseAuth ?? FirebaseAuth.instance {
    _dio = Dio(
      BaseOptions(
        baseUrl: ApiConfig.baseUrl,
        connectTimeout: const Duration(seconds: 15),
        receiveTimeout: const Duration(seconds: 30),
        headers: {'Content-Type': 'application/json'},
        extra: {'withCredentials': true}, // Важно: отправка cookie на вебе
      ),
    );

    // Interceptor для добавления Authorization header
    _dio.interceptors.add(
      InterceptorsWrapper(
        onRequest: (options, handler) async {
          final path = options.path;

          // Skip Authorization header for public endpoints
          if (!path.contains('/auth/login') &&
              !path.contains('/auth/register') &&
              !path.contains('/auth/forgot-password') &&
              !path.contains('/auth/reset-password') &&
              !path.contains('/auth/google') &&
              !path.contains('/auth/verify-reset-code')) {
            var accessToken = kIsWeb
                ? getAccessTokenFromLocalStorage()
                : _sharedPreferences?.getString('access_token');
            if (accessToken == null || accessToken.isEmpty) {
              try {
                accessToken = await _firebaseAuth.currentUser?.getIdToken(true);
              } catch (_) {
                AppLogger.warning(
                  '[ApiClient] Ошибка получения Firebase ID Token',
                );
              }
            }
            if (accessToken != null && accessToken.isNotEmpty) {
              options.headers['Authorization'] = 'Bearer $accessToken';
            }
          }
          return handler.next(options);
        },
        onError: (DioException err, ErrorInterceptorHandler handler) async {
          final timestamp = DateTime.now().toIso8601String();
          final statusCode = err.response?.statusCode;

          developer.log(
            '[$timestamp] [ApiClient] [Interceptor 1 onError] DioException caught: ${err.type} ${err.requestOptions.path} - $statusCode',
            name: 'ApiClient',
            level: 1000,
          );

          // Авто-очистка токена при 401 Unauthorized
          if (statusCode == 401) {
            AppLogger.warning(
              '[$timestamp] [ApiClient] 401 Unauthorized — авто-очистка токена',
            );
            try {
              await _sharedPreferences?.remove('access_token');
              await _sharedPreferences?.remove('refresh_token');
              await _sharedPreferences?.remove('user_session');
              if (kIsWeb) {
                clearAccessTokenFromLocalStorage();
              }
            } catch (_) {}
          }

          return handler.next(err);
        },
      ),
    );

    // Сохраняем токены только для ответов на запросы авторизации.
    _dio.interceptors.add(
      InterceptorsWrapper(
        onResponse: (response, handler) async {
          final path = response.requestOptions.path;
          final data = response.data;
          if (data is Map &&
              (path.contains('/auth/login') ||
                  path.contains('/auth/register') ||
                  path.contains('/auth/google') ||
                  path.contains('/auth/refresh'))) {
            final tokens = data['tokens'];
            if (tokens is Map) {
              final accessToken = tokens['access_token'];
              final refreshToken = tokens['refresh_token'];
              if (accessToken is String && accessToken.isNotEmpty) {
                await _sharedPreferences?.setString(
                  'access_token',
                  accessToken,
                );
                if (kIsWeb) saveTokenToLocalStorage(accessToken);
              }
              if (refreshToken is String && refreshToken.isNotEmpty) {
                await _sharedPreferences?.setString(
                  'refresh_token',
                  refreshToken,
                );
              }
            }
          }
          return handler.next(response);
        },
        onError: (DioException err, ErrorInterceptorHandler handler) async {
          final timestamp = DateTime.now().toIso8601String();
          final statusCode = err.response?.statusCode;

          if (statusCode != 401) {
            // 401 обрабатывается в AuthInterceptor
            AppLogger.error(
              '[$timestamp] [ApiClient] HTTP ошибка $statusCode на ${err.requestOptions.path}',
            );
          }

          return handler.next(err);
        },
      ),
    );

    // Interceptor 3: Auth — перехват 401 с диагностикой
    _dio.interceptors.add(
      AuthInterceptor(sharedPreferences: _sharedPreferences),
    );
  }

  Dio get raw => _dio;

  /// Внутренний конструктор для использования с кастомным Dio
  /// (например, для Weather API без авторизации)
  ApiClient.internal(Dio dio, {FirebaseAuth? firebaseAuth})
    : _dio = dio,
      _sharedPreferences = null,
      _firebaseAuth = firebaseAuth ?? FirebaseAuth.instance;

  String _normalizePath(String path) {
    if (path.startsWith('http://') || path.startsWith('https://')) return path;
    final relative = path.replaceFirst(RegExp(r'^/+'), '');
    return _dio.options.baseUrl.endsWith('/') ? relative : '/$relative';
  }

  // GET-запрос
  Future<Response> get(String path, {Map<String, dynamic>? params}) async {
    try {
      final response = await _dio.get(
        _normalizePath(path),
        queryParameters: params,
      );
      return response;
    } on DioException catch (e) {
      throw mapError(e);
    }
  }

  // POST-запрос
  Future<Response> post(String path, {dynamic data}) async {
    try {
      return await _dio.post(_normalizePath(path), data: data);
    } on DioException catch (e) {
      throw mapError(e);
    }
  }

  // PUT-запрос
  Future<Response> put(String path, {dynamic data}) async {
    try {
      final response = await _dio.put(_normalizePath(path), data: data);
      return response;
    } on DioException catch (e) {
      throw mapError(e);
    }
  }

  // DELETE-запрос
  Future<Response> delete(String path) async {
    try {
      final response = await _dio.delete(_normalizePath(path));
      return response;
    } on DioException catch (e) {
      throw mapError(e);
    }
  }

  ApiException mapError(Object e) {
    if (e is DioException) {
      if (e.type == DioExceptionType.connectionTimeout ||
          e.type == DioExceptionType.receiveTimeout ||
          e.type == DioExceptionType.sendTimeout) {
        return const NetworkException('Нет соединения');
      }
      if (e.response?.statusCode == 401) {
        return const UnauthorizedException('Требуется авторизация');
      }

      // Извлекаем конкретное сообщение об ошибке из тела ответа бэкенда
      final responseData = e.response?.data;
      if (responseData is Map) {
        // Формат validation errors: {"error": "validation failed", "errors": {"field": "msg"}}
        if (responseData.containsKey('errors') &&
            responseData['errors'] is Map) {
          final errors = responseData['errors'] as Map;
          if (errors.isNotEmpty) {
            final messages = errors.values.map((v) => v.toString()).join('; ');
            return ApiException(messages);
          }
        }
        // Формат простой ошибки: {"error": "message"}
        if (responseData.containsKey('error') &&
            responseData['error'] is String) {
          final msg = responseData['error'] as String;
          if (msg.isNotEmpty && msg != 'validation failed') {
            return ApiException(msg);
          }
        }
      }

      return ApiException(
        'Ошибка сервера: ${e.response?.statusCode ?? 'unknown'}',
      );
    }
    return const ApiException('Неизвестная ошибка');
  }
}

class ApiException implements Exception {
  final String message;
  const ApiException(this.message);

  @override
  String toString() => message;
}

class NetworkException extends ApiException {
  const NetworkException(super.message);
}

class UnauthorizedException extends ApiException {
  const UnauthorizedException(super.message);
}

/// Interceptor для обработки 401 Unauthorized
///
/// - Логирует диагностику (есть ли токен, валидность)
/// - Очищает невалидный токен из SharedPreferences
/// - Пробрасывает ошибку с понятным сообщением
class AuthInterceptor extends Interceptor {
  final SharedPreferences? sharedPreferences;

  AuthInterceptor({this.sharedPreferences});

  @override
  void onError(DioException err, ErrorInterceptorHandler handler) {
    if (err.response?.statusCode == 401) {
      final timestamp = DateTime.now().toIso8601String();
      final path = '${err.requestOptions.method} ${err.requestOptions.path}';

      developer.log(
        '[$timestamp] [AuthInterceptor] ╔═══════════════════════════════════════════',
        name: 'AuthInterceptor',
        level: 1000,
      );
      developer.log(
        '[$timestamp] [AuthInterceptor] ║ 401 Unauthorized',
        name: 'AuthInterceptor',
        level: 1000,
      );
      developer.log(
        '[$timestamp] [AuthInterceptor] ║ Path: $path',
        name: 'AuthInterceptor',
        level: 1000,
      );

      // Проверяем наличие токена
      final token = sharedPreferences?.getString('access_token');
      if (token == null || token.isEmpty) {
        developer.log(
          '[$timestamp] [AuthInterceptor] ║ Токен ОТСУТСТВУЕТ — запрос ушёл без авторизации',
          name: 'AuthInterceptor',
          level: 1000,
        );
        AppLogger.error('[AuthInterceptor] 401: запрос без токена на $path');
      } else {
        developer.log(
          '[$timestamp] [AuthInterceptor] ║ Токен ПРИСУТСТВУЕТ (${token.length} chars), но не валиден',
          name: 'AuthInterceptor',
          level: 1000,
        );
        AppLogger.error(
          '[AuthInterceptor] 401: токен истёк или невалиден на $path',
        );
      }

      developer.log(
        '[$timestamp] [AuthInterceptor] ╚═══════════════════════════════════════════',
        name: 'AuthInterceptor',
        level: 1000,
      );
    }

    // Пробрасываем ошибку дальше (ApiClient.mapError() преобразует в UnauthorizedException)
    handler.next(err);
  }
}
